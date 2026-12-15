// Package llm owns the current model, agents, providers, limiters and health state.
package llm

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	llmpool "github.com/Autumn-27/artex/builder/llm/pool"
	llmrec "github.com/Autumn-27/artex/builder/llm/record"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/Autumn-27/norma/llm"
)

type Runtime struct {
	// Serializes reloads with invalidation. Readers never need this lock.
	reloadMu  sync.Mutex
	currentMu sync.RWMutex
	current   currentModel

	taskMu sync.Mutex
	tasks  map[string]*TaskAgents

	taskStore db.TaskStore
	agents    db.AgentStore
	init      sync.Once
	pg        *db.DB
	store     db.ModelRuntimeStore
	profiles  db.LLMStore
	settings  db.SettingsStore
	jobs      lifecycle.Group
	recording atomic.Bool

	provCacheMu   sync.Mutex
	provByProfile map[int64]*provEntry
	provCacheGen  uint64
	llmHealth     *llmpool.Registry
}

type provEntry struct {
	chat *agent.ChatAgent // protected by provCacheMu
	prov llm.Provider
	cfg  dto.ModelConfig
}

var shared Runtime

func Get() *Runtime { return &shared }

// Initialize borrows the explicitly initialized database. Repeated construction
// by the same application owner never resets caches or circuit breakers.
func (r *Runtime) Initialize() {
	r.initialize(db.GetDB(), db.NewModelRuntimeStore(), db.NewLLMStore(), db.NewSettingsStore())
}
func (r *Runtime) initialize(pg *db.DB, store db.ModelRuntimeStore, profiles db.LLMStore, settings db.SettingsStore) {
	r.init.Do(func() {
		r.pg, r.store = pg, store
		r.profiles, r.settings = profiles, settings
		r.agents = db.NewAgentStoreWithDB(pg)
		r.taskStore = db.NewTaskStoreWithDB(pg)
		r.provByProfile = make(map[int64]*provEntry)
		r.llmHealth = llmpool.NewRegistry(r.persistHealth, r.forgetHealth)
		if r.store == nil {
			return
		}
		r.recording.Store(r.settings != nil && r.settings.GetBool("llm_record", false))
		if rows, err := r.store.LoadLLMHealth(); err == nil {
			for _, h := range rows {
				st := llmpool.State{Fails: h.Fails, Trips: h.Trips, LastError: h.LastError, LastAt: h.LastAt}
				if h.OpenUntil != nil {
					st.OpenUntil = *h.OpenUntil
				}
				r.llmHealth.Restore(h.ProfileID, st)
				log.Printf("[llmpool] 恢复熔断状态: 配置 #%d 冷却至 %s", h.ProfileID, st.OpenUntil.Format(time.RFC3339))
			}
		}
	})
}

func (r *Runtime) persistHealth(id int64, st llmpool.State) {
	if r.store == nil {
		return
	}
	h := db.LLMHealth{ProfileID: id, Fails: st.Fails, Trips: st.Trips, LastError: st.LastError}
	if !st.OpenUntil.IsZero() {
		t := st.OpenUntil
		h.OpenUntil = &t
	}
	r.submit(func() {
		if err := r.store.SaveLLMHealth(h); err != nil {
			log.Printf("persist model health: %v", err)
		}
	})
}
func (r *Runtime) forgetHealth(id int64) {
	if r.store != nil {
		r.submit(func() { _ = r.store.ClearLLMHealth(id) })
	}
}
func (r *Runtime) submit(run func()) {
	_, finish, ok := r.jobs.Begin(context.Background())
	if !ok {
		return
	}
	go func() { defer finish(); run() }()
}

// Close is called after model users exit and before the shared pool closes.
func (r *Runtime) Close() {
	r.jobs.Wait()
	// The process owner outlives application bindings. Drop agents holding
	// engine, guard and settings references once their users have stopped.
	r.currentMu.Lock()
	r.current = currentModel{}
	r.currentMu.Unlock()
	r.InvalidateProfiles()
}

func (r *Runtime) RecordingEnabled() bool      { return r.recording.Load() }
func (r *Runtime) SetRecordingEnabled(on bool) { r.recording.Store(on) }
func (r *Runtime) HealthSnapshot() map[int64]dto.LLMHealthState {
	out := make(map[int64]dto.LLMHealthState)
	for id, st := range r.llmHealth.Snapshot() {
		out[id] = dto.LLMHealthState{Fails: st.Fails, Trips: st.Trips, OpenUntil: st.OpenUntil, LastError: st.LastError, LastAt: st.LastAt}
	}
	return out
}
func (r *Runtime) ResetHealth(id int64) { r.llmHealth.Reset(id) }

// WorkerRetryRules reads the live global rules, independent of profile changes
// that can occur during a single worker run.
func (r *Runtime) WorkerRetryRules() (intent, empty dto.RetryRule) {
	if r.profiles == nil {
		return dto.RetryRule{}, dto.RetryRule{}
	}
	p := r.profiles.LLMRetryPolicy()
	return dto.RetryRule(p.Intent), dto.RetryRule(p.Empty)
}

func (r *Runtime) ApplyRetryPolicy() {
	var pol db.LLMRetryPolicy
	if r.profiles != nil {
		pol = r.profiles.LLMRetryPolicy()
	}
	r.llmHealth.SetPolicy(pol.Breaker.Attempts, pol.Breaker.Interval())
}
func (r *Runtime) ActiveConfig() (dto.ModelConfig, string, bool) {
	if r.profiles == nil {
		return dto.ModelConfig{}, "", false
	}
	p, err := r.profiles.ActiveProfile()
	if err != nil || p == nil {
		return dto.ModelConfig{}, "", false
	}
	cfg, ok := r.profileConfig(p)
	return cfg, p.Name, ok
}
func FromEnv() (dto.ModelConfig, bool) {
	cfg, ok := llmclient.FromEnv()
	return dto.ModelConfig(cfg), ok
}
func ConfigFrom(in dto.LLMConfig) dto.ModelConfig {
	c := dto.ModelConfig(llmclient.ConfigFrom(in.Provider, in.Model, in.BaseURL, in.APIKey, in.Proxy))
	c.RatePerSecond, c.RatePerMinute = in.RatePerSecond, in.RatePerMinute
	c.ContextWindowK = in.ContextWindowK
	c.ThinkingType, c.ReasoningEffort = in.ThinkingType, in.ReasoningEffort
	c.Stream, c.SessionHeaderKey = in.Streaming, in.SessionHeaderKey
	return c
}

// NewProvider builds the unkeyed environment/UI fallback. Persisted profiles
// always go through ProviderForProfile so their limiter is shared.
func (r *Runtime) NewProvider(cfg dto.ModelConfig, name string) (llm.Provider, error) {
	prov, err := llmclient.Config(cfg).NewProvider()
	if err != nil {
		return nil, err
	}
	prov = llmrec.Wrap(prov, r.pg, cfg.Model, name, cfg.ThinkingType, cfg.ReasoningEffort, r.RecordingEnabled)
	return sideruntime.BindProvider(prov, cfg, 0, name), nil
}

func (r *Runtime) LoadProfileConfig(id int64) (dto.ModelConfig, bool) {
	if r.profiles == nil {
		return dto.ModelConfig{}, false
	}
	p, err := r.profiles.ProfileByID(id)
	if err != nil || p == nil {
		return dto.ModelConfig{}, false
	}
	return r.profileConfig(p)
}

// profileConfig is the single persisted-profile conversion used by both loaders.
func (r *Runtime) profileConfig(p *db.LLMProfile) (dto.ModelConfig, bool) {
	cfg := dto.ModelConfig(llmclient.ConfigFrom(p.Format, p.Model, p.BaseURL, p.APIKey, p.Proxy))
	cfg.RatePerSecond, cfg.RatePerMinute = p.RatePerSecond, p.RatePerMinute
	cfg.ContextWindowK = p.ContextWindowK
	cfg.ThinkingType = p.ThinkingType
	cfg.ReasoningEffort = p.ReasoningEffort
	cfg.Stream = p.Streaming
	cfg.MaxTokens, cfg.MaxTokensField = p.MaxTokens, p.MaxTokensField
	cfg.SessionHeaderKey = p.SessionHeaderKey
	cfg.Retry = resolveRetry(p.Retry, r.profiles.LLMRetryPolicy())
	if cfg.APIKey == "" {
		return cfg, false
	}
	return cfg, true
}

// poolMember builds one chain member from a profile, reusing the per-profile
// provider cache so every agent pointing at the same profile shares one provider
// (hence one rate limiter). Returns nil when the profile can't be built.
func (r *Runtime) poolMember(p *db.LLMProfile, rank int) *llmpool.Member {
	prov, cfg, ok := r.ProviderForProfile(p.ID)
	if !ok {
		return nil
	}
	return &llmpool.Member{
		ID: p.ID, Name: p.Name, Model: p.Model, Format: p.Format,
		Priority: p.Priority, Active: p.IsDefault, Rank: rank,
		WindowTokens: cfg.CompactionWindow(), Prov: prov,
	}
}

// poolChain reads the failover chain from the DB. headID/headProv/headCfg describe
// the member that must lead the chain — the globally active profile on the normal
// path, or an explicitly bound one when bound-profile fallback is on. The head is
// passed in (rather than resolved through the cache) so the already-built
// provider is reused instead of duplicated.
//
// Returns nil when failover is off or the chain has fewer than two usable members
// — callers then use the bare provider, which is byte-for-byte the old behavior.
func (r *Runtime) poolChain(headID int64, headProv llm.Provider, headCfg dto.ModelConfig) *llmpool.Pool {
	if r.store == nil || r.profiles == nil || r.settings == nil || !r.settings.GetBool("llm_pool_enabled", false) {
		return nil
	}
	profs, err := r.store.PoolProfiles()
	if err != nil {
		log.Printf("[llmpool] 读取轮询链失败: %v", err)
		return nil
	}
	var head *db.LLMProfile
	for _, p := range profs {
		if p.ID == headID {
			head = p
			break
		}
	}
	if head == nil { // head excluded from the chain (bound + pool_exclude) — still leads
		if p, err := r.profiles.ProfileByID(headID); err == nil && p != nil {
			head = p
		} else {
			return nil
		}
	}
	members := []*llmpool.Member{{
		ID: head.ID, Name: head.Name, Model: head.Model, Format: head.Format,
		Priority: head.Priority, Active: head.IsDefault, Rank: llmpool.RankActive,
		WindowTokens: headCfg.CompactionWindow(), Prov: headProv,
	}}
	for _, p := range profs {
		if p.ID == headID {
			continue
		}
		// The globally active profile outranks the others when it isn't the head
		// (bound-fallback chains), so it stays the first fallback tried.
		rank := p.Priority
		if p.IsDefault {
			rank = llmpool.RankActive - 1
		}
		if m := r.poolMember(p, rank); m != nil {
			members = append(members, m)
		}
	}
	if len(members) < 2 {
		return nil // nothing to fail over to
	}
	return llmpool.New(members, r.llmHealth)
}

// poolForActive wraps the globally-active provider in the failover chain. Returns
// prov unchanged when failover is off or there's nothing to fall back to.
func (r *Runtime) PoolForActive(activeID int64, prov llm.Provider, cfg dto.ModelConfig) llm.Provider {
	pool := r.poolChain(activeID, prov, cfg)
	if pool == nil {
		return prov
	}
	names := make([]string, 0, len(pool.Members()))
	for _, m := range pool.Members() {
		names = append(names, m.Name+"/"+m.Model)
	}
	log.Printf("[llmpool] LLM 轮询已启用，链路(%d): %v", len(names), names)
	return pool
}

// poolForBinding wraps a BOUND profile's provider so it falls back to the chain.
// Only active when both the failover master switch and the bound-fallback switch
// are on; otherwise a bound profile stays exclusive (fails hard), which is the
// default and the documented precedence.
func (r *Runtime) PoolForBinding(id int64, prov llm.Provider, cfg dto.ModelConfig) llm.Provider {
	if r.store == nil || r.settings == nil || !r.settings.GetBool("llm_pool_enabled", false) || !r.settings.GetBool("llm_pool_bind_fallback", false) {
		return prov
	}
	if pool := r.poolChain(id, prov, cfg); pool != nil {
		return pool
	}
	return prov
}
func resolveRetry(o db.RetryOverride, pol db.LLMRetryPolicy) dto.ModelRetryConfig {
	connect := o.Connect.Or(pol.Connect)
	empty := o.Empty.Or(pol.Empty)
	stream := o.Stream.Or(pol.Stream)
	return dto.ModelRetryConfig{
		// 次数在这里保持「0=默认 / 负=关闭」的原始语义:SDK 的 MaxRetries /
		// EmptyResponseRetries 与之完全同构,交给它自己解析即可。
		ConnectAttempts: connect.Attempts, ConnectInterval: connect.Interval(),
		EmptyAttempts: empty.Attempts, EmptyInterval: empty.Interval(),
		StreamAttempts: stream.Attempts, StreamInterval: stream.Interval(),
	}
}

func IsQuotaExhaustedMessage(message string) bool { return llmclient.IsQuotaExhaustedMessage(message) }

func (r *Runtime) ProviderForProfile(id int64) (llm.Provider, dto.ModelConfig, bool) {
	if e := r.profileEntry(id); e != nil {
		return e.prov, e.cfg, true
	}
	return nil, dto.ModelConfig{}, false
}

func (r *Runtime) profileEntry(id int64) *provEntry {
	for {
		r.provCacheMu.Lock()
		if e := r.provByProfile[id]; e != nil {
			r.provCacheMu.Unlock()
			return e
		}
		generation := r.provCacheGen
		r.provCacheMu.Unlock()
		cfg, ok := r.LoadProfileConfig(id)
		if !ok {
			return nil
		}
		prov, err := llmclient.Config(cfg).NewProvider()
		if err != nil {
			log.Printf("[engine] build provider for LLM profile %d failed: %v", id, err)
			return nil
		}
		// Wrap with recorder, tagged with this profile's name.
		if p, _ := r.profiles.ProfileByID(id); p != nil {
			prov = llmrec.Wrap(prov, r.pg, cfg.Model, p.Name, cfg.ThinkingType, cfg.ReasoningEffort, r.RecordingEnabled)
			prov = sideruntime.BindProvider(prov, cfg, id, p.Name)
		}
		r.provCacheMu.Lock()
		if generation != r.provCacheGen {
			r.provCacheMu.Unlock()
			continue
		}
		entry := r.provByProfile[id]
		if entry == nil {
			entry = &provEntry{prov: prov, cfg: cfg}
			r.provByProfile[id] = entry
			log.Printf("[engine] built provider for LLM profile %d (%s / %s)", id, cfg.Provider(), cfg.Model)
		}
		r.provCacheMu.Unlock()
		return entry
	}
}
