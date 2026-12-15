package llm

import (
	"log"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	"github.com/Autumn-27/norma/llm"
)

// The task fallback may be a pool. Side requests must always use its concrete
// head. Publish both together with the chat fallback and its exact configuration.
type currentModel struct {
	config           dto.ModelConfig
	name             string
	provider, direct llm.Provider
	chat             *agent.ChatAgent
}

func (r *Runtime) snapshot() currentModel {
	r.currentMu.RLock()
	defer r.currentMu.RUnlock()
	return r.current
}

func (r *Runtime) Current() (dto.ModelConfig, string, bool) {
	c := r.snapshot()
	return c.config, c.name, c.provider != nil
}

func (r *Runtime) Ready() bool     { return r.snapshot().provider != nil }
func (r *Runtime) ChatReady() bool { return r.snapshot().chat != nil }

func (r *Runtime) GlobalProvider() (llm.Provider, dto.ModelConfig, bool) {
	c := r.snapshot()
	return c.provider, c.config, c.provider != nil
}

func (r *Runtime) DirectProvider() (llm.Provider, dto.ModelConfig, bool) {
	c := r.snapshot()
	return c.direct, c.config, c.direct != nil
}

func (r *Runtime) publish(c currentModel) {
	r.currentMu.Lock()
	r.current = c
	r.currentMu.Unlock()
	// Construction takes the task cache lock and may read the current model.
	// Never take the task lock while holding the publication lock.
	r.invalidateTasks()
}

// Execution borrows application resources for agent construction and wakeup.
// It has no cache or synchronization of its own.
type Execution struct {
	*Runtime
	Dir         string
	Proxy       trafficruntime.AgentProxy
	Options     component.AgentOptions
	Assembler   agent.ToolAssembler
	Interceptor component.Intercept
	Tasks       ModelTasks
}

// Apply installs an environment or UI configuration. A matching persisted
// profile must share its provider (including its limiter) with bound agents.
func (e Execution) Apply(cfg dto.ModelConfig, name string) error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	return e.apply(cfg, name)
}

func (e Execution) apply(cfg dto.ModelConfig, name string) error {
	if !e.hasAgentResources() {
		return errAgentEnvironment
	}
	var direct llm.Provider
	var activeID int64
	if e.profiles != nil {
		if p, err := e.profiles.ActiveProfile(); err == nil && p != nil {
			activeID = p.ID
			if active, ok := e.LoadProfileConfig(p.ID); ok && active == cfg {
				direct, _, _ = e.ProviderForProfile(p.ID)
			}
		}
	}
	if direct == nil {
		var err error
		direct, err = e.NewProvider(cfg, name)
		if err != nil {
			return err
		}
	}
	prov := direct
	if activeID != 0 {
		prov = e.PoolForActive(activeID, direct, cfg)
	}
	chat := e.newChat(prov, cfg)
	e.publish(currentModel{config: cfg, name: name, provider: prov, direct: direct, chat: chat})
	e.Tasks.NotifyActive()
	return nil
}

// ReapplyActive is best effort. Keep the last working snapshot on failure.
func (e Execution) ReapplyActive() {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	cfg, name, ok := e.ActiveConfig()
	if !ok {
		return
	}
	if err := e.apply(cfg, name); err != nil {
		log.Printf("[engine] reapply active profile failed: %v", err)
		return
	}
	log.Printf("[engine] LLM reapplied from active profile: %s / %s", cfg.Provider(), cfg.Model)
}

func (e Execution) Rebuild() error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	cfg, name, ok := e.Current()
	if !ok {
		return nil
	}
	return e.apply(cfg, name)
}

// Agent settings affect task agents even when there is no global provider.
func (e Execution) RefreshAgents() {
	e.invalidateTasks()
	_ = e.Rebuild()
}

// RestoreOnStartup prefers a saved configuration. If applying it fails,
// leave the engine idle instead of silently switching providers.
func (e Execution) RestoreOnStartup() {
	if cfg, name, ok := e.ActiveConfig(); ok {
		if err := e.Apply(cfg, name); err != nil {
			log.Printf("[engine] saved LLM config init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from DB: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else if cfg, ok := FromEnv(); ok {
		if err := e.Apply(cfg, ""); err != nil {
			log.Printf("[engine] env provider init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from env: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else {
		log.Printf("[engine] no LLM provider configured — engine idle until set via /api/llm or env")
	}
}
