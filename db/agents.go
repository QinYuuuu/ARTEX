package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// ---------- Agents / prompts ----------

type Agent struct {
	ID               int64  `json:"id"`
	Key              string `json:"key"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Role             string `json:"role"`
	Builtin          bool   `json:"builtin"`
	Enabled          bool   `json:"enabled"`
	LLMProfileID     *int64 `json:"llm_profile_id"`                // 绑定的 LLM 配置;nil=跟随任务/会话 pin,再回退全局激活
	MaxTurns         int    `json:"max_turns"`                     // 单次运行最大轮次;0=不限制
	RunSecs          int    `json:"run_seconds" bun:"run_seconds"` // worker 单次运行墙钟上限(秒);0=不限制
	WebSearch        bool   `json:"web_search"`                    // 是否启用网络搜索(受系统全局开关门控)
	InteractiveShell bool   `json:"interactive_shell"`             // 是否启用交互式 shell(持久 PTY 会话工具族)
	WrapupPrompt     string `json:"wrapup_prompt"`                 // 收尾提示词(超时/步数耗尽时的 settlement 提示);空=用代码内置默认
	WrapupMaxTurns   int    `json:"wrapup_max_turns"`              // 收尾阶段自身的轮数预算;0=用代码内置默认(按 agent)
	// 任务级超时收尾词(与 per-run 两套;仅 worker/planner 用);空/0=用代码内置默认。
	TaskTimeoutWrapupPrompt   string `json:"task_timeout_wrapup_prompt"`
	TaskTimeoutWrapupMaxTurns int    `json:"task_timeout_wrapup_max_turns"`
	// P3 触发后处理策略(仅自定义 agent 有意义):
	// TriggerRunMode  serial|parallel — 串行排队 / 每次触发各自并发一个会话
	// TriggerMergeMode by_task|all|none — 仅 serial 用:同任务合并 / 全部合并 / 不合并
	// TriggerMaxParallel — 仅 parallel 用的每 agent 并发上限;0=不限
	TriggerRunMode     string `json:"trigger_run_mode"`
	TriggerMergeMode   string `json:"trigger_merge_mode"`
	TriggerMaxParallel int    `json:"trigger_max_parallel"`
}

const agentCols = `id, key, name, description, role, builtin, enabled, llm_profile_id, max_turns,
 COALESCE(run_seconds, 600) AS run_seconds, web_search, interactive_shell,
 wrapup_prompt, wrapup_max_turns, task_timeout_wrapup_prompt, task_timeout_wrapup_max_turns,
 COALESCE(trigger_run_mode, 'serial') AS trigger_run_mode,
 COALESCE(trigger_merge_mode, 'all') AS trigger_merge_mode,
 COALESCE(trigger_max_parallel, 5) AS trigger_max_parallel`

func (s *agentStore) ListAgents() ([]*Agent, error) {
	var out []*Agent
	err := s.db.Core.NewSelect().Table("agents").ColumnExpr(agentCols).Order("id").Scan(context.Background(), &out)
	return out, err
}

func (s *agentStore) GetAgentByKey(key string) (*Agent, error) {
	if err := postgresTextError(key); err != nil {
		return nil, err
	}
	var a Agent
	err := s.db.Core.NewSelect().Table("agents").ColumnExpr(agentCols).Where("key = ?", key).Scan(context.Background(), &a)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// AgentBindingCounts returns per-agent binding counts in a few grouped queries
// (NO N+1): visible MCP servers and skills keyed by agent id, and bound tools
// keyed by agent key (tools.agents is a JSONB array of agent keys). Missing keys
// mean zero. Used to show "MCP N · Skill N · 工具 N" on the agent cards.
func (s *agentStore) AgentBindingCounts() (mcp map[int64]int, skill map[int64]int, tools map[string]int, err error) {
	ctx := context.Background()
	mcp, skill, tools = map[int64]int{}, map[int64]int{}, map[string]int{}
	byID := func(q *bun.SelectQuery, into map[int64]int) error {
		var counts []struct {
			AgentID int64
			N       int
		}
		if err := q.Column("agent_id").Where("enabled").Group("agent_id").Scan(ctx, &counts); err != nil {
			return err
		}
		for _, row := range counts {
			into[row.AgentID] = row.N
		}
		return nil
	}
	err = byID(s.db.Core.NewSelect().Table("agent_visibility").ColumnExpr("count(DISTINCT resource_id) AS n").Where("resource_kind = 'mcp'"), mcp)
	if err != nil {
		return
	}
	err = byID(s.db.Core.NewSelect().Table("agent_skill_visibility").ColumnExpr("count(*) AS n"), skill)
	if err != nil {
		return
	}
	var counts []struct {
		Elem string
		N    int
	}
	err = s.db.Core.NewSelect().Table("tools").TableExpr("jsonb_array_elements_text(agents) AS elem").
		Column("elem").ColumnExpr("count(*) AS n").Group("elem").Scan(ctx, &counts)
	if err != nil {
		return
	}
	for _, row := range counts {
		tools[row.Elem] = row.N
	}
	return
}

// CreateAgent inserts a custom (builtin=false) conversational agent with role
// 'assistant'. Returns the new row. Callers validate key/name upstream; the DB
// enforces key charset + uniqueness and the role check constraint.
func (s *agentStore) CreateAgent(key, name, description string) (*Agent, error) {
	if err := postgresTextError(key, name, description); err != nil {
		return nil, err
	}
	values := map[string]any{"key": key, "name": name, "description": bun.NullZero(description), "role": "assistant", "builtin": false, "enabled": true}
	var a Agent
	if err := s.db.Core.NewInsert().Table("agents").Model(&values).Returning(agentCols).Scan(context.Background(), &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// UpdateAgentMeta updates a custom agent's display name + description. Built-in
// agents are left untouched (guarded by the caller / the builtin flag).
func (s *agentStore) UpdateAgentMeta(key, name, description string) error {
	if err := postgresTextError(key, name, description); err != nil {
		return err
	}
	_, err := s.db.Core.NewUpdate().Table("agents").Set("name = ?", name).Set("description = ?", bun.NullZero(description)).
		Where("key = ?", key).Where("NOT builtin").Exec(context.Background())
	return err
}

// DeleteAgent removes a custom agent. Built-in agents are protected by the
// builtin=false guard. agent_prompts / agent_prompt_vars / visibility rows cascade
// via FK; tools.agents bindings for the key are cleaned by the caller.
func (s *agentStore) DeleteAgent(key string) error {
	if err := postgresTextError(key); err != nil {
		return err
	}
	_, err := s.db.Core.NewDelete().Table("agents").Where("key = ?", key).Where("NOT builtin").Exec(context.Background())
	return err
}

func (s *agentStore) updateAgent(key string) *bun.UpdateQuery {
	return s.db.Core.NewUpdate().Table("agents").Where("key = ?", key).Err(postgresTextError(key))
}

// SetAgentMaxTurns updates an agent's max_turns (0 = unlimited).
func (s *agentStore) SetAgentMaxTurns(key string, maxTurns int) error {
	if maxTurns < 0 {
		maxTurns = 0
	}
	_, err := s.updateAgent(key).Set("max_turns = ?", maxTurns).Exec(context.Background())
	return err
}

// SetAgentLLMProfile binds an agent to a specific LLM profile (id != nil), or clears
// the binding (id == nil) so the agent follows the task/conversation pin, else the
// global active profile. Precedence at runtime: agent binding → task/conv pin → active.
func (s *agentStore) SetAgentLLMProfile(key string, id *int64) error {
	if err := postgresTextError(key); err != nil {
		return err
	}
	return s.db.setProfileReference("agents", "key", key, id)
}

// SetAgentWebSearch toggles whether an agent uses network search (still gated by
// the global web-search master switch + backend/key config).
func (s *agentStore) SetAgentWebSearch(key string, on bool) error {
	_, err := s.updateAgent(key).Set("web_search = ?", on).Exec(context.Background())
	return err
}

// SetAgentInteractiveShell toggles whether an agent gets the interactive shell
// (持久 PTY 会话) tool family + Bash 提示词联动(见 docs/交互式shell设计.md §14.2).
func (s *agentStore) SetAgentInteractiveShell(key string, on bool) error {
	_, err := s.updateAgent(key).Set("interactive_shell = ?", on).Exec(context.Background())
	return err
}

// SetAgentWrapupPrompt stores an agent's wrap-up (settlement) prompt. Empty string
// means "use the code built-in default" — resolved at runtime by resolveWrapup.
func (s *agentStore) SetAgentWrapupPrompt(key, prompt string) error {
	_, err := s.updateAgent(key).Set("wrapup_prompt = ?", prompt).Err(postgresTextError(prompt)).Exec(context.Background())
	return err
}

// SetAgentWrapupMaxTurns stores the wrap-up phase's own turn budget. 0 means "use
// the code built-in default" — resolved at runtime by resolveWrapupTurns.
func (s *agentStore) SetAgentWrapupMaxTurns(key string, n int) error {
	_, err := s.updateAgent(key).Set("wrapup_max_turns = ?", n).Exec(context.Background())
	return err
}

// SetAgentTaskTimeoutWrapup stores an agent's task-timeout wrap-up prompt (empty =
// use code built-in default; only worker/planner have one) and its turn budget
// (0 = default). Resolved at runtime by resolveTaskTimeoutWrapup / …Turns.
func (s *agentStore) SetAgentTaskTimeoutWrapup(key, prompt string, maxTurns int) error {
	_, err := s.updateAgent(key).Set("task_timeout_wrapup_prompt = ?", prompt).Set("task_timeout_wrapup_max_turns = ?", maxTurns).Err(postgresTextError(prompt)).Exec(context.Background())
	return err
}

// SetAgentRunSeconds updates an agent's run_seconds wall-clock budget (0 = unlimited).
func (s *agentStore) SetAgentRunSeconds(key string, runSecs int) error {
	if runSecs < 0 {
		runSecs = 0
	}
	_, err := s.updateAgent(key).Set("run_seconds = ?", runSecs).Exec(context.Background())
	return err
}

// SetAgentTriggerBehavior stores an agent's P3 trigger post-processing策略:
// runMode(serial|parallel) / mergeMode(by_task|all|none) / maxParallel(parallel 用,0=不限)。
// 枚举做白名单校验,非法值回落默认,避免脏数据把调度 pump 带偏。
func (s *agentStore) SetAgentTriggerBehavior(key, runMode, mergeMode string, maxParallel int) error {
	switch runMode {
	case "serial", "parallel":
	default:
		runMode = "serial"
	}
	switch mergeMode {
	case "by_task", "all", "none":
	default:
		mergeMode = "by_task"
	}
	if maxParallel < 0 {
		maxParallel = 0
	}
	_, err := s.updateAgent(key).Set("trigger_run_mode = ?", runMode).Set("trigger_merge_mode = ?", mergeMode).Set("trigger_max_parallel = ?", maxParallel).Exec(context.Background())
	return err
}

type PromptVar struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Example     string `json:"example"`
	Source      string `json:"source"`
}

func (s *agentStore) PromptVars(agentID int64) ([]PromptVar, error) {
	out := []PromptVar{}
	err := s.db.Core.NewSelect().Table("agent_prompt_vars").ColumnExpr("var_name AS name, description, example, source").
		Where("agent_id = ?", agentID).Order("var_name").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CurrentPrompt returns the agent's active template text ("" if none set yet).
func (s *agentStore) CurrentPrompt(agentID int64) (string, error) {
	var tmpl string
	err := s.db.Core.NewSelect().TableExpr("agents AS a").Column("p.template_text").
		Join("JOIN agent_prompts AS p ON p.id = a.current_prompt_id").Where("a.id = ?", agentID).Scan(context.Background(), &tmpl)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return tmpl, err
}

// SeedPromptIfEmpty writes the code-default template as the agent's first prompt
// version ONLY when it has none yet (current_prompt_id IS NULL). Mirrors
// SeedTool's first-insert-only philosophy: a user's edited prompt is never
// clobbered on restart. Idempotent — a no-op once any version exists.
func (s *agentStore) SeedPromptIfEmpty(agentID int64, tmpl string) error {
	var cur sql.NullInt64
	if err := s.db.Core.NewSelect().Table("agents").Column("current_prompt_id").Where("id = ?", agentID).Scan(context.Background(), &cur); err != nil {
		return err
	}
	if cur.Valid {
		return nil // already seeded or user-edited → leave it
	}
	_, err := s.SavePrompt(agentID, tmpl, "内置默认", "system")
	return err
}

// ResetPromptToDefault appends the code-default template as a new version and
// points current at it — the explicit "恢复为内置默认" action.
func (s *agentStore) ResetPromptToDefault(agentID int64, tmpl string) (int, error) {
	return s.SavePrompt(agentID, tmpl, "恢复为内置默认", "system")
}

// SavePrompt appends a new version and points current_prompt_id at it.
func (s *agentStore) SavePrompt(agentID int64, template, note, by string) (int, error) {
	if err := postgresTextError(template, note, by); err != nil {
		return 0, err
	}
	var ver int
	err := s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		if err := tx.Core.NewSelect().Table("agent_prompts").ColumnExpr("COALESCE(max(version), 0) + 1").
			Where("agent_id = ?", agentID).Scan(ctx, &ver); err != nil {
			return err
		}
		values := map[string]any{"agent_id": agentID, "version": ver, "template_text": template, "note": bun.NullZero(note), "updated_by": bun.NullZero(by)}
		var pid int64
		if err := tx.Core.NewInsert().Table("agent_prompts").Model(&values).Returning("id").Scan(ctx, &pid); err != nil {
			return err
		}
		_, err := tx.Core.NewUpdate().Table("agents").Set("current_prompt_id = ?", pid).Where("id = ?", agentID).Exec(ctx)
		return err
	})
	if err != nil {
		return 0, err
	}
	return ver, nil
}

type PromptVersion struct {
	Version   int       `json:"version"`
	Template  string    `json:"template_text"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"ts"`
}

func (s *agentStore) ListPromptVersions(agentID int64) ([]PromptVersion, error) {
	out := []PromptVersion{}
	err := s.db.Core.NewSelect().Table("agent_prompts").ColumnExpr("version, template_text AS template, note, created_at").
		Where("agent_id = ?", agentID).Order("version DESC").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AgentStore owns Agent management persistence and borrows the initialized pool.
// Existing prompt-version and profile-binding transactions remain authoritative.
type AgentStore interface {
	SeedFindingRetester(context.Context, string) error
	ListAgents() ([]*Agent, error)
	GetAgentByKey(key string) (*Agent, error)
	AgentBindingCounts() (mcp map[int64]int, skill map[int64]int, tools map[string]int, err error)
	CreateAgent(key, name, description string) (*Agent, error)
	UpdateAgentMeta(key, name, description string) error
	DeleteAgent(key string) error
	SetAgentMaxTurns(key string, maxTurns int) error
	SetAgentLLMProfile(key string, id *int64) error
	SetAgentWebSearch(key string, on bool) error
	SetAgentInteractiveShell(key string, on bool) error
	SetAgentWrapupPrompt(key, prompt string) error
	SetAgentWrapupMaxTurns(key string, n int) error
	SetAgentTaskTimeoutWrapup(key, prompt string, maxTurns int) error
	SetAgentRunSeconds(key string, runSecs int) error
	SetAgentTriggerBehavior(key, runMode, mergeMode string, maxParallel int) error
	PromptVars(agentID int64) ([]PromptVar, error)
	CurrentPrompt(agentID int64) (string, error)
	SeedPromptIfEmpty(agentID int64, tmpl string) error
	ResetPromptToDefault(agentID int64, tmpl string) (int, error)
	SavePrompt(agentID int64, template, note, by string) (int, error)
	ListPromptVersions(agentID int64) ([]PromptVersion, error)
	AgentVisible(id int64, kind string) ([]int64, error)
	AgentSkillNames(id int64) ([]string, error)
	ListProfiles() ([]*LLMProfile, error)
	ProfileByID(id int64) (*LLMProfile, error)
	RemoveAgentFromToolBindings(agentKey string) error
	DeleteTriggersForAgent(agentKey string) error
	ListTriggersFor(agentKey string) ([]*AgentTrigger, error)
	CreateTrigger(t *AgentTrigger) (*AgentTrigger, error)
	UpdateTrigger(t *AgentTrigger) error
	DeleteTrigger(id int64) error
}

type agentStore struct{ db *DB }

var _ AgentStore = (*agentStore)(nil)

// NewAgentStore borrows the published shared connection without initializing it.
func NewAgentStore() AgentStore { return NewAgentStoreWithDB(GetDB()) }

// NewAgentStoreWithDB borrows a connection owned by the application lifecycle.
func NewAgentStoreWithDB(pg *DB) AgentStore {
	if pg == nil {
		return nil
	}
	return &agentStore{db: pg}
}

// Legacy runtime callers forward to the same implementation until they migrate.
func (d *DB) ListAgents() ([]*Agent, error) { return NewAgentStoreWithDB(d).ListAgents() }

func (d *DB) GetAgentByKey(key string) (*Agent, error) {
	return NewAgentStoreWithDB(d).GetAgentByKey(key)
}

func (d *DB) AgentBindingCounts() (mcp map[int64]int, skill map[int64]int, tools map[string]int, err error) {
	return NewAgentStoreWithDB(d).AgentBindingCounts()
}

func (d *DB) CreateAgent(key, name, description string) (*Agent, error) {
	return NewAgentStoreWithDB(d).CreateAgent(key, name, description)
}

func (d *DB) UpdateAgentMeta(key, name, description string) error {
	return NewAgentStoreWithDB(d).UpdateAgentMeta(key, name, description)
}

func (d *DB) DeleteAgent(key string) error { return NewAgentStoreWithDB(d).DeleteAgent(key) }

func (d *DB) SetAgentMaxTurns(key string, maxTurns int) error {
	return NewAgentStoreWithDB(d).SetAgentMaxTurns(key, maxTurns)
}

func (d *DB) SetAgentLLMProfile(key string, id *int64) error {
	return NewAgentStoreWithDB(d).SetAgentLLMProfile(key, id)
}

func (d *DB) SetAgentWebSearch(key string, on bool) error {
	return NewAgentStoreWithDB(d).SetAgentWebSearch(key, on)
}

func (d *DB) SetAgentInteractiveShell(key string, on bool) error {
	return NewAgentStoreWithDB(d).SetAgentInteractiveShell(key, on)
}

func (d *DB) SetAgentWrapupPrompt(key, prompt string) error {
	return NewAgentStoreWithDB(d).SetAgentWrapupPrompt(key, prompt)
}

func (d *DB) SetAgentWrapupMaxTurns(key string, n int) error {
	return NewAgentStoreWithDB(d).SetAgentWrapupMaxTurns(key, n)
}

func (d *DB) SetAgentTaskTimeoutWrapup(key, prompt string, maxTurns int) error {
	return NewAgentStoreWithDB(d).SetAgentTaskTimeoutWrapup(key, prompt, maxTurns)
}

func (d *DB) SetAgentRunSeconds(key string, runSecs int) error {
	return NewAgentStoreWithDB(d).SetAgentRunSeconds(key, runSecs)
}

func (d *DB) SetAgentTriggerBehavior(key, runMode, mergeMode string, maxParallel int) error {
	return NewAgentStoreWithDB(d).SetAgentTriggerBehavior(key, runMode, mergeMode, maxParallel)
}

func (d *DB) PromptVars(agentID int64) ([]PromptVar, error) {
	return NewAgentStoreWithDB(d).PromptVars(agentID)
}

func (d *DB) CurrentPrompt(agentID int64) (string, error) {
	return NewAgentStoreWithDB(d).CurrentPrompt(agentID)
}

func (d *DB) SeedPromptIfEmpty(agentID int64, tmpl string) error {
	return NewAgentStoreWithDB(d).SeedPromptIfEmpty(agentID, tmpl)
}

func (d *DB) ResetPromptToDefault(agentID int64, tmpl string) (int, error) {
	return NewAgentStoreWithDB(d).ResetPromptToDefault(agentID, tmpl)
}

func (d *DB) SavePrompt(agentID int64, template, note, by string) (int, error) {
	return NewAgentStoreWithDB(d).SavePrompt(agentID, template, note, by)
}

func (d *DB) ListPromptVersions(agentID int64) ([]PromptVersion, error) {
	return NewAgentStoreWithDB(d).ListPromptVersions(agentID)
}

func (s *agentStore) AgentVisible(id int64, kind string) ([]int64, error) {
	return s.db.AgentVisible(id, kind)
}

func (s *agentStore) AgentSkillNames(id int64) ([]string, error) { return s.db.AgentSkillNames(id) }

func (s *agentStore) ListProfiles() ([]*LLMProfile, error) { return s.db.ListProfiles() }

func (s *agentStore) ProfileByID(id int64) (*LLMProfile, error) { return s.db.ProfileByID(id) }

func (s *agentStore) RemoveAgentFromToolBindings(agentKey string) error {
	return s.db.RemoveAgentFromToolBindings(agentKey)
}

func (s *agentStore) DeleteTriggersForAgent(agentKey string) error {
	return s.db.DeleteTriggersForAgent(agentKey)
}

func (s *agentStore) ListTriggersFor(agentKey string) ([]*AgentTrigger, error) {
	return s.db.ListTriggersFor(agentKey)
}

func (s *agentStore) CreateTrigger(t *AgentTrigger) (*AgentTrigger, error) {
	return s.db.CreateTrigger(t)
}

func (s *agentStore) UpdateTrigger(t *AgentTrigger) error { return s.db.UpdateTrigger(t) }

func (s *agentStore) DeleteTrigger(id int64) error { return s.db.DeleteTrigger(id) }

// SeedFindingRetester installs the editable agent, prompt and completion flag in
// one transaction. The advisory lock serializes concurrent startup migrations;
// existing agents and later user edits or deletion remain authoritative.
func (s *agentStore) SeedFindingRetester(ctx context.Context, prompt string) error {
	const flag = "finding_retester_seed_v1"
	return s.db.RunInTx(ctx, func(ctx context.Context, tx Operator) error {
		if _, err := tx.Core.NewSelect().ColumnExpr("pg_advisory_xact_lock(7337741010)").Exec(ctx); err != nil {
			return err
		}
		var done string
		err := tx.Core.NewSelect().Table("settings").Column("value").Where("key = ?", flag).Scan(ctx, &done)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if done == "true" {
			return nil
		}
		values := map[string]any{
			"key": FindingRetestAgentKey, "name": "漏洞复测",
			"description": "从漏洞详情手动启动，读取原证据并保存独立复测结论。",
			"role":        "assistant", "builtin": false, "enabled": true,
		}
		var id int64
		err = tx.Core.NewInsert().Model(&values).Table("agents").
			On("CONFLICT (key) DO NOTHING").Returning("id").Scan(ctx, &id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if id > 0 {
			values := map[string]any{"agent_id": id, "version": 1, "template_text": prompt, "note": "内置默认", "updated_by": "system"}
			var pid int64
			if err := tx.Core.NewInsert().Model(&values).Table("agent_prompts").Returning("id").Scan(ctx, &pid); err != nil {
				return err
			}
			if _, err := tx.Core.NewUpdate().Table("agents").Set("current_prompt_id = ?", pid).Where("id = ?", id).Exec(ctx); err != nil {
				return err
			}
		}
		setting := map[string]any{"key": flag, "value": "true"}
		_, err = tx.Core.NewInsert().Model(&setting).Table("settings").
			On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").Exec(ctx)
		return err
	})
}
