package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"
)

// ---------- LLM profiles ----------

type LLMProfile struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	Format        string  `json:"format"`
	BaseURL       string  `json:"base_url,omitempty"`
	Proxy         string  `json:"proxy,omitempty"` // LLM 出站代理(http/https/socks5);空=用环境变量
	Model         string  `json:"model"`
	APIKey        string  `json:"-"` // never serialized to UI
	APIKeyHint    string  `json:"api_key_hint,omitempty"`
	RatePerSecond float64 `json:"rate_per_second"`
	RatePerMinute float64 `json:"rate_per_minute"`
	// ContextWindowK is the model's context window in K tokens, used to size
	// compaction thresholds. 0 = use a 200K default; capped at 1000 (1M).
	ContextWindowK int `json:"context_window_k"`
	// ThinkingType 独立控制思考「开关」(thinking.type):"" = 不发送(默认);
	// "disabled" = 显式关闭; "enabled" = 开启. 与 ReasoningEffort 解耦.
	ThinkingType string `json:"thinking_type"`
	// ReasoningEffort 独立控制思考「强度」:"" = 不发送(默认);
	// "low"/"medium"/"high"/"xhigh"/"max" = 对应强度. 见 client.Config.NewProvider.
	ReasoningEffort string `json:"reasoning_effort"`
	IsDefault       bool   `json:"is_default"`
	// Priority orders the failover chain: higher goes first. The ACTIVE profile
	// (IsDefault) always heads the chain regardless of this value.
	Priority int `json:"priority"`
	// PoolExclude=true keeps this profile out of the failover chain — it stays
	// usable when an agent/task binds it explicitly, it just never gets picked up
	// as a fallback target.
	PoolExclude bool `json:"pool_exclude"`
	// Streaming selects the wire protocol: true (default) = streaming (SSE);
	// false = real non-streaming (stream:false, single JSON response via
	// Provider.Complete). Non-streaming sidesteps flaky gateway SSE at the cost of
	// live in-run progress. Maps to client.Config.Stream.
	Streaming bool `json:"streaming"`
	// MaxTokens caps a single reply's output in tokens. 0 = send no cap and let
	// the endpoint's own default apply (the historical behaviour). Unlike
	// ContextWindowK — the model's total capacity, used locally to size compaction
	// — this value travels with every request.
	MaxTokens int `json:"max_tokens"`
	// MaxTokensField picks the request key carrying MaxTokens, for format
	// "openai" only: "" = max_tokens (default); "max_completion_tokens" = the
	// newer key, which OpenAI's reasoning models require and whose budget covers
	// reasoning tokens plus visible output. Ignored by anthropic and
	// openai-responses, which name the field themselves.
	MaxTokensField string `json:"max_tokens_field"`
	// SessionHeaderKey, when non-empty, names a custom HTTP header sent on every
	// request built from this profile; its value is the current run's session id
	// (chat conversation / worker intent). For gateways that key prompt caching
	// or sticky routing off a session-id header. "" = not sent. Maps to
	// client.Config.SessionHeaderKey.
	SessionHeaderKey string `json:"session_header_key"`
	// Retry overrides this profile's share of the retry ladder. Zero value =
	// inherit the global policy (LLMRetryPolicy), so an untouched profile behaves
	// exactly as before. See RetryOverride.
	Retry RetryOverride `json:"retry" bun:"embed:retry_"`
}

// RetryOverride is one profile's optional override of the three retry layers
// that are per-endpoint: 建连(connect) / 空响应(empty) / 同 provider 安全窗口
// (stream). Each rule's zero value means "inherit the global policy"; see
// RetryRule for the -1 / 0 / >0 semantics.
type RetryOverride struct {
	Connect RetryRule `json:"connect" bun:"embed:connect_"`
	Empty   RetryRule `json:"empty" bun:"embed:empty_"`
	Stream  RetryRule `json:"stream" bun:"embed:stream_"`
}

// Only runtime reads select the key. Management lists select the hint instead.
func (d *DB) profiles() *bun.SelectQuery {
	return d.Core.NewSelect().Table("llm_profiles").
		Column("id", "name", "format", "base_url", "proxy", "model", "rate_per_second", "rate_per_minute",
			"context_window_k", "reasoning_effort", "is_default", "priority", "pool_exclude", "thinking_type",
			"max_tokens", "max_tokens_field", "session_header_key", "retry_connect_attempts", "retry_connect_interval_ms",
			"retry_empty_attempts", "retry_empty_interval_ms", "retry_stream_attempts", "retry_stream_interval_ms").
		ColumnExpr("COALESCE(streaming, true) AS streaming")
}

func (d *DB) ListProfiles() ([]*LLMProfile, error) {
	var out []*LLMProfile
	err := d.profiles().Column("api_key_hint").Order("id").Scan(context.Background(), &out)
	return out, err
}

func keyedProfile(q *bun.SelectQuery) (*LLMProfile, error) {
	var p LLMProfile
	err := q.Column("api_key").Scan(context.Background(), &p)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

// ActiveProfile returns the default (active) profile with its api key, or nil.
func (d *DB) ActiveProfile() (*LLMProfile, error) {
	return keyedProfile(d.profiles().Where("is_default").Limit(1))
}

// ProfileByID returns one profile with its api key by id, or nil if not found.
func (d *DB) ProfileByID(id int64) (*LLMProfile, error) {
	return keyedProfile(d.profiles().Where("id = ?", id))
}

// PoolProfiles returns the active profile first, then keyed fallback profiles
// by descending priority, with stable ID ordering for equal priorities.
func (d *DB) PoolProfiles() ([]*LLMProfile, error) {
	var out []*LLMProfile
	err := d.profiles().Column("api_key").Where("api_key <> ''").Where("is_default OR NOT pool_exclude").
		Order("is_default DESC", "priority DESC", "id").Scan(context.Background(), &out)
	return out, err
}

// SaveProfile inserts (id==0) or updates a profile. Empty apiKey on update keeps existing.
func (d *DB) SaveProfile(p *LLMProfile) (int64, error) {
	if err := postgresTextError(p.Name, p.Format, p.BaseURL, p.Proxy, p.Model, p.ReasoningEffort, p.ThinkingType, p.MaxTokensField, p.SessionHeaderKey); err != nil {
		return p.ID, err
	}
	r := p.Retry.Clamped()
	values := map[string]any{
		"name": p.Name, "format": p.Format, "base_url": bun.NullZero(p.BaseURL), "proxy": bun.NullZero(p.Proxy), "model": p.Model,
		"rate_per_second": p.RatePerSecond, "rate_per_minute": p.RatePerMinute, "context_window_k": p.ContextWindowK,
		"reasoning_effort": p.ReasoningEffort, "priority": p.Priority, "pool_exclude": p.PoolExclude,
		"thinking_type": p.ThinkingType, "streaming": p.Streaming, "max_tokens": p.MaxTokens,
		"max_tokens_field": p.MaxTokensField, "session_header_key": p.SessionHeaderKey,
		"retry_connect_attempts": r.Connect.Attempts, "retry_connect_interval_ms": r.Connect.IntervalMS,
		"retry_empty_attempts": r.Empty.Attempts, "retry_empty_interval_ms": r.Empty.IntervalMS,
		"retry_stream_attempts": r.Stream.Attempts, "retry_stream_interval_ms": r.Stream.IntervalMS,
	}
	if p.ID == 0 || p.APIKey != "" {
		hint := p.APIKeyHint
		if len(p.APIKey) >= 4 {
			hint = "…" + p.APIKey[len(p.APIKey)-4:]
		}
		if err := postgresTextError(p.APIKey, hint); err != nil {
			return p.ID, err
		}
		values["api_key"] = bun.NullZero(p.APIKey)
		values["api_key_hint"] = bun.NullZero(hint)
	}
	ctx := context.Background()
	if p.ID == 0 {
		var id int64
		err := d.Core.NewInsert().Table("llm_profiles").Model(&values).Returning("id").Scan(ctx, &id)
		return id, err
	}
	_, err := d.Core.NewUpdate().Table("llm_profiles").Model(&values).Where("id = ?", p.ID).Exec(ctx)
	return p.ID, err
}

var (
	ErrActiveLLMProfileDelete      = errors.New("cannot delete the active LLM profile; activate another profile first")
	ErrLLMProfileReferencesChanged = errors.New("LLM profile references changed while deleting; retry the request")
	ErrLLMProfileNotFound          = errors.New("LLM profile not found")
)

func (d *DB) DeleteProfile(id int64) error {
	return d.DeleteProfileContext(context.Background(), id)
}

// DeleteProfileContext removes a non-default profile while preserving the task
// failover cursor. Reference changes are retried because a task, agent, or
// conversation may start pointing at the profile between the initial scan and
// the profile row lock. A bound prevents a continuously changing workload from
// keeping an HTTP request alive forever.
func (d *DB) DeleteProfileContext(ctx context.Context, id int64) error {
	const (
		maxAttempts = 8
		maxDuration = 15 * time.Second
	)
	ctx, cancel := context.WithTimeout(ctx, maxDuration)
	defer cancel()
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := d.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
			return deleteProfile(ctx, tx.Core, id)
		})
		if !errors.Is(err, ErrLLMProfileReferencesChanged) {
			return err
		}
	}
	return fmt.Errorf("%w: profile %d", ErrLLMProfileReferencesChanged, id)
}

type profileReference struct {
	Kind string
	ID   int64
}

// Use the same predicates when locking children and rechecking the reference
// set after acquiring the profile lock.
func profileReferences(tx bun.IDB, table string, id int64) *bun.SelectQuery {
	q := tx.NewSelect().Table(table).ColumnExpr("?::text AS kind", table).Column("id").Where("llm_profile_id = ?", id)
	if table == "tasks" {
		chain := tx.NewSelect().Table("task_llm_profiles").ColumnExpr("1").Where("task_id = tasks.id").Where("profile_id = ?", id)
		q.WhereOr("active_llm_profile_id = ?", id).WhereOr("EXISTS (?)", chain)
	}
	return q
}

func deleteProfile(ctx context.Context, tx bun.IDB, id int64) error {
	// Match the setters' child-before-profile order. Sort overlapping task chains
	// consistently so two deletions cannot lock the same rows in opposite orders.
	locked := make(map[profileReference]struct{})
	var recheck *bun.SelectQuery
	for _, table := range []string{"tasks", "agents", "conversations"} {
		var refs []profileReference
		if err := profileReferences(tx, table, id).Order("id").For("UPDATE").Scan(ctx, &refs); err != nil {
			return err
		}
		for _, ref := range refs {
			locked[ref] = struct{}{}
		}
		q := profileReferences(tx, table, id)
		if recheck == nil {
			recheck = q
		} else {
			recheck.UnionAll(q)
		}
	}

	var isDefault bool
	err := tx.NewSelect().Table("llm_profiles").Column("is_default").Where("id = ?", id).For("UPDATE").Scan(ctx, &isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLLMProfileNotFound
	}
	if err != nil {
		return err
	}
	if isDefault {
		return ErrActiveLLMProfileDelete
	}

	// A reference may have committed between the initial scan and profile lock.
	// Roll back and retry instead of taking another child lock in reverse order.
	var current []profileReference
	if err := recheck.Scan(ctx, &current); err != nil {
		return err
	}
	for _, ref := range current {
		if _, ok := locked[ref]; !ok {
			return ErrLLMProfileReferencesChanged
		}
	}

	var affected []struct {
		TaskID    int64
		Position  int
		WasActive bool
	}
	if err := tx.NewSelect().TableExpr("task_llm_profiles AS x").Column("x.task_id", "x.position").
		ColumnExpr("COALESCE(t.active_llm_profile_id = ?, false) AS was_active", id).
		Join("JOIN tasks AS t ON t.id = x.task_id").Where("x.profile_id = ?", id).Order("x.task_id").Scan(ctx, &affected); err != nil {
		return err
	}
	if _, err := tx.NewDelete().Table("llm_profiles").Where("id = ?", id).Exec(ctx); err != nil {
		return err
	}
	for _, task := range affected {
		update := tx.NewUpdate().Table("tasks").Set("llm_chain_revision = llm_chain_revision + 1").Where("id = ?", task.TaskID)
		if task.WasActive {
			// Only advance past the deleted cursor. With no successor, clear the
			// explicit chain and fall back to the agent/global provider.
			var next *int64
			err := tx.NewSelect().Table("task_llm_profiles").Column("profile_id").
				Where("task_id = ?", task.TaskID).Where("position > ?", task.Position).Where("status = 'ready'").
				Order("position").Limit(1).Scan(ctx, &next)
			if errors.Is(err, sql.ErrNoRows) {
				if _, err := tx.NewDelete().Table("task_llm_profiles").Where("task_id = ?", task.TaskID).Exec(ctx); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			update.Set("active_llm_profile_id = ?", next).Set("llm_profile_id = ?", next)
		}
		if _, err := update.Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// SetActiveProfile makes one profile the global default (single-default invariant).
func (d *DB) SetActiveProfile(id int64) error {
	return d.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		if _, err := tx.Core.NewUpdate().Table("llm_profiles").Set("is_default = false").Where("is_default").Exec(ctx); err != nil {
			return err
		}
		res, err := tx.Core.NewUpdate().Table("llm_profiles").Set("is_default = true").Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrLLMProfileNotFound
		}
		return nil
	})
}

// Agent and conversation bindings both lock their child before the profile.
// Updating an unknown child remains a no-op even if the requested profile is missing.
func (d *DB) setProfileReference(table, column string, value any, profileID *int64) error {
	return d.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		var id int64
		err := tx.Core.NewSelect().Table(table).Column("id").Where("? = ?", bun.Ident(column), value).For("UPDATE").Scan(ctx, &id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := lockLLMProfileForReference(ctx, tx.Core, profileID); err != nil {
			return err
		}
		_, err = tx.Core.NewUpdate().Table(table).Set("llm_profile_id = ?", profileID).Where("id = ?", id).Exec(ctx)
		return err
	})
}

func lockLLMProfileForReference(ctx context.Context, tx bun.IDB, profileID *int64) error {
	if profileID == nil {
		return nil
	}
	var lockedID int64
	err := tx.NewSelect().Table("llm_profiles").Column("id").Where("id = ?", *profileID).For("KEY SHARE").Scan(ctx, &lockedID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLLMProfileNotFound
	}
	return err
}

// LLM 重试策略：五层重试的「次数 + 间隔」全局配置，见 docs/LLM重试设计.md。
// 存在 settings 表的一个 JSON 值里 —— 它是整机一份的运行参数，不值得为它开一张表；
// 读取走内置默认兜底，所以键不存在(全新库/从未配置过)时行为与写死常量时代完全一致。

const settingLLMRetryPolicy = "llm_retry_policy"

// RetryRule is one layer's knob pair. The zero value means "unset":
//
//	Attempts   0 = 用内置默认次数; -1 = 关闭该层重试; >0 = 用该值
//	IntervalMS 0 = 用该层原本的间隔策略(通常是指数退避); >0 = 改用固定毫秒间隔
//
// -1 是「显式关掉」而不是「0 次」，因为 0 已经被「未配置」占用了。
type RetryRule struct {
	Attempts   int `json:"attempts"`
	IntervalMS int `json:"interval_ms"`
}

// Interval returns the configured fixed interval, or 0 when unset (caller keeps
// its own default ladder).
func (r RetryRule) Interval() time.Duration {
	if r.IntervalMS <= 0 {
		return 0
	}
	return time.Duration(r.IntervalMS) * time.Millisecond
}

// Or returns the rule with each unset field filled in from fallback. Used to
// layer a profile override on top of the global policy field by field, so a
// profile that only pins the interval still inherits the global count.
func (r RetryRule) Or(fallback RetryRule) RetryRule {
	if r.Attempts == 0 {
		r.Attempts = fallback.Attempts
	}
	if r.IntervalMS == 0 {
		r.IntervalMS = fallback.IntervalMS
	}
	return r
}

// retry knob bounds. A count above the cap turns a blip into a token bonfire;
// an interval above an hour outlives any transient failure worth waiting out.
const (
	maxRetryAttempts   = 20
	maxRetryIntervalMS = 3600_000 // 1h
)

// Clamped returns the rule with out-of-range values pulled back into the sane
// band (attempts within [-1, 20], interval within [0, 1h]).
func (r RetryRule) Clamped() RetryRule {
	if r.Attempts < -1 {
		r.Attempts = -1
	}
	if r.Attempts > maxRetryAttempts {
		r.Attempts = maxRetryAttempts
	}
	if r.IntervalMS < 0 {
		r.IntervalMS = 0
	}
	if r.IntervalMS > maxRetryIntervalMS {
		r.IntervalMS = maxRetryIntervalMS
	}
	return r
}

// Clamped bounds a profile's override the same way the global policy is bounded,
// so a hand-crafted API payload can't land a value the CHECK constraint rejects.
func (o RetryOverride) Clamped() RetryOverride {
	o.Connect, o.Empty, o.Stream = o.Connect.Clamped(), o.Empty.Clamped(), o.Stream.Clamped()
	return o
}

// LLMRetryPolicy holds the五层 retry configuration. Connect/Empty/Stream are the
// per-request layers (a profile may override them, see LLMProfile.Retry);
// Breaker and Intent are process-wide by nature and live only here.
type LLMRetryPolicy struct {
	// Connect：SDK 建连重试(连接重置/超时/429/5xx，流开始前)。默认 3 次、指数退避。
	Connect RetryRule `json:"connect"`
	// Empty：SDK 空响应重试(完成但无 content block，仅 openai 格式)。默认 2 次、指数退避。
	Empty RetryRule `json:"empty"`
	// Stream：同 provider 安全窗口重试(未交付输出前的断流重放)。默认 2 次、0.5s 起指数(封顶 4s)。
	Stream RetryRule `json:"stream"`
	// Breaker：轮询熔断。Attempts=连续几次瞬时失败触发熔断(默认 3，-1=瞬时失败不熔断，
	// 硬失败如余额不足/密钥失效仍立即熔断)；IntervalMS=固定冷却时长(0=默认 1/5/30min 梯度)。
	Breaker RetryRule `json:"breaker"`
	// Intent：worker 以 model_error 收场后的整条意图重跑。默认 2 次、固定 3s。
	Intent RetryRule `json:"intent"`
}

// Clamped returns the policy with every rule clamped.
func (p LLMRetryPolicy) Clamped() LLMRetryPolicy {
	p.Connect, p.Empty, p.Stream = p.Connect.Clamped(), p.Empty.Clamped(), p.Stream.Clamped()
	p.Breaker, p.Intent = p.Breaker.Clamped(), p.Intent.Clamped()
	return p
}

// LLMRetryPolicy reads the global retry policy. A missing or unparseable value
// yields the zero policy — i.e. every layer on its built-in default.
func (d *DB) LLMRetryPolicy() LLMRetryPolicy {
	var p LLMRetryPolicy
	if d == nil {
		return p
	}
	raw, ok, err := d.GetSetting(settingLLMRetryPolicy)
	if err != nil || !ok || raw == "" {
		return p
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return LLMRetryPolicy{}
	}
	return p.Clamped()
}

// SetLLMRetryPolicy persists the global retry policy (values are clamped first).
func (d *DB) SetLLMRetryPolicy(p LLMRetryPolicy) error {
	raw, err := json.Marshal(p.Clamped())
	if err != nil {
		return err
	}
	return d.SetSetting(settingLLMRetryPolicy, string(raw))
}
