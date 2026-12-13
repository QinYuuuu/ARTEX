package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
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
	LLMProfileID     *int64 `json:"llm_profile_id"`    // 绑定的 LLM 配置;nil=跟随任务/会话 pin,再回退全局激活
	MaxTurns         int    `json:"max_turns"`         // 单次运行最大轮次;0=不限制
	RunSecs          int    `json:"run_seconds"`       // worker 单次运行墙钟上限(秒);0=不限制
	WebSearch        bool   `json:"web_search"`        // 是否启用网络搜索(受系统全局开关门控)
	InteractiveShell bool   `json:"interactive_shell"` // 是否启用交互式 shell(持久 PTY 会话工具族)
	WrapupPrompt     string `json:"wrapup_prompt"`     // 收尾提示词(超时/步数耗尽时的 settlement 提示);空=用代码内置默认
	WrapupMaxTurns   int    `json:"wrapup_max_turns"`  // 收尾阶段自身的轮数预算;0=用代码内置默认(按 agent)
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

const agentCols = `id,key,name,COALESCE(description,''),role,builtin,enabled,COALESCE(max_turns,0),COALESCE(run_seconds,600),COALESCE(web_search,false),COALESCE(interactive_shell,false),COALESCE(wrapup_prompt,''),COALESCE(wrapup_max_turns,0),COALESCE(task_timeout_wrapup_prompt,''),COALESCE(task_timeout_wrapup_max_turns,0),COALESCE(trigger_run_mode,'serial'),COALESCE(trigger_merge_mode,'all'),COALESCE(trigger_max_parallel,5),llm_profile_id`

func scanAgent(sc interface{ Scan(...any) error }) (*Agent, error) {
	var a Agent
	var prof sql.NullInt64 // llm_profile_id 可空:未绑定时为 NULL
	err := sc.Scan(&a.ID, &a.Key, &a.Name, &a.Description, &a.Role, &a.Builtin, &a.Enabled, &a.MaxTurns, &a.RunSecs, &a.WebSearch, &a.InteractiveShell, &a.WrapupPrompt, &a.WrapupMaxTurns, &a.TaskTimeoutWrapupPrompt, &a.TaskTimeoutWrapupMaxTurns, &a.TriggerRunMode, &a.TriggerMergeMode, &a.TriggerMaxParallel, &prof)
	if err == nil && prof.Valid {
		v := prof.Int64
		a.LLMProfileID = &v
	}
	return &a, err
}

func (s *agentStore) ListAgents() ([]*Agent, error) {
	rows, err := s.db.Query(`SELECT ` + agentCols + ` FROM agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *agentStore) GetAgentByKey(key string) (*Agent, error) {
	a, err := scanAgent(s.db.QueryRow(`SELECT `+agentCols+` FROM agents WHERE key=$1`, key))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return a, nil
}

// AgentBindingCounts returns per-agent binding counts in a few grouped queries
// (NO N+1): visible MCP servers and skills keyed by agent id, and bound tools
// keyed by agent key (tools.agents is a JSONB array of agent keys). Missing keys
// mean zero. Used to show "MCP N · Skill N · 工具 N" on the agent cards.
func (s *agentStore) AgentBindingCounts() (mcp map[int64]int, skill map[int64]int, tools map[string]int, err error) {
	mcp, skill, tools = map[int64]int{}, map[int64]int{}, map[string]int{}
	byID := func(q string, into map[int64]int) error {
		rows, e := s.db.Query(q)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var n int
			if e := rows.Scan(&id, &n); e != nil {
				return e
			}
			into[id] = n
		}
		return rows.Err()
	}
	if err = byID(`SELECT agent_id, count(DISTINCT resource_id) FROM agent_visibility WHERE resource_kind='mcp' AND enabled GROUP BY agent_id`, mcp); err != nil {
		return
	}
	if err = byID(`SELECT agent_id, count(*) FROM agent_skill_visibility WHERE enabled GROUP BY agent_id`, skill); err != nil {
		return
	}
	rows, e := s.db.Query(`SELECT elem, count(*) FROM tools, jsonb_array_elements_text(agents) AS elem GROUP BY elem`)
	if e != nil {
		err = e
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		if e := rows.Scan(&k, &n); e != nil {
			err = e
			return
		}
		tools[k] = n
	}
	err = rows.Err()
	return
}

// CreateAgent inserts a custom (builtin=false) conversational agent with role
// 'assistant'. Returns the new row. Callers validate key/name upstream; the DB
// enforces key charset + uniqueness and the role check constraint.
func (s *agentStore) CreateAgent(key, name, description string) (*Agent, error) {
	a, err := scanAgent(s.db.QueryRow(`
INSERT INTO agents(key, name, description, role, builtin, enabled)
VALUES ($1, $2, NULLIF($3,''), 'assistant', false, true)
RETURNING `+agentCols, key, name, description))
	if err != nil {
		return nil, err
	}
	return a, nil
}

// UpdateAgentMeta updates a custom agent's display name + description. Built-in
// agents are left untouched (guarded by the caller / the builtin flag).
func (s *agentStore) UpdateAgentMeta(key, name, description string) error {
	_, err := s.db.Exec(`UPDATE agents SET name=$2, description=NULLIF($3,'') WHERE key=$1 AND builtin=false`, key, name, description)
	return err
}

// DeleteAgent removes a custom agent. Built-in agents are protected by the
// builtin=false guard. agent_prompts / agent_prompt_vars / visibility rows cascade
// via FK; tools.agents bindings for the key are cleaned by the caller.
func (s *agentStore) DeleteAgent(key string) error {
	_, err := s.db.Exec(`DELETE FROM agents WHERE key=$1 AND builtin=false`, key)
	return err
}

// SetAgentMaxTurns updates an agent's max_turns (0 = unlimited).
func (s *agentStore) SetAgentMaxTurns(key string, maxTurns int) error {
	if maxTurns < 0 {
		maxTurns = 0
	}
	_, err := s.db.Exec(`UPDATE agents SET max_turns=$1 WHERE key=$2`, maxTurns, key)
	return err
}

// SetAgentLLMProfile binds an agent to a specific LLM profile (id != nil), or clears
// the binding (id == nil) so the agent follows the task/conversation pin, else the
// global active profile. Precedence at runtime: agent binding → task/conv pin → active.
func (s *agentStore) SetAgentLLMProfile(key string, id *int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// DeleteProfile locks reference rows before the profile row. Keep the same
	// order here so a concurrent rebind cannot form a child/profile deadlock.
	var agentID int64
	if err := tx.QueryRow(`SELECT id FROM agents WHERE key=$1 FOR UPDATE`, key).Scan(&agentID); err != nil {
		if err == sql.ErrNoRows {
			// Preserve the previous UPDATE semantics: an unknown key is a no-op.
			return tx.Commit()
		}
		return err
	}
	if err := lockLLMProfileForReference(tx, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agents SET llm_profile_id=$1 WHERE id=$2`, id, agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetAgentWebSearch toggles whether an agent uses network search (still gated by
// the global web-search master switch + backend/key config).
func (s *agentStore) SetAgentWebSearch(key string, on bool) error {
	_, err := s.db.Exec(`UPDATE agents SET web_search=$1 WHERE key=$2`, on, key)
	return err
}

// SetAgentInteractiveShell toggles whether an agent gets the interactive shell
// (持久 PTY 会话) tool family + Bash 提示词联动(见 docs/交互式shell设计.md §14.2).
func (s *agentStore) SetAgentInteractiveShell(key string, on bool) error {
	_, err := s.db.Exec(`UPDATE agents SET interactive_shell=$1 WHERE key=$2`, on, key)
	return err
}

// SetAgentWrapupPrompt stores an agent's wrap-up (settlement) prompt. Empty string
// means "use the code built-in default" — resolved at runtime by resolveWrapup.
func (s *agentStore) SetAgentWrapupPrompt(key, prompt string) error {
	_, err := s.db.Exec(`UPDATE agents SET wrapup_prompt=$1 WHERE key=$2`, prompt, key)
	return err
}

// SetAgentWrapupMaxTurns stores the wrap-up phase's own turn budget. 0 means "use
// the code built-in default" — resolved at runtime by resolveWrapupTurns.
func (s *agentStore) SetAgentWrapupMaxTurns(key string, n int) error {
	_, err := s.db.Exec(`UPDATE agents SET wrapup_max_turns=$1 WHERE key=$2`, n, key)
	return err
}

// SetAgentTaskTimeoutWrapup stores an agent's task-timeout wrap-up prompt (empty =
// use code built-in default; only worker/planner have one) and its turn budget
// (0 = default). Resolved at runtime by resolveTaskTimeoutWrapup / …Turns.
func (s *agentStore) SetAgentTaskTimeoutWrapup(key, prompt string, maxTurns int) error {
	_, err := s.db.Exec(`UPDATE agents SET task_timeout_wrapup_prompt=$1, task_timeout_wrapup_max_turns=$2 WHERE key=$3`, prompt, maxTurns, key)
	return err
}

// SetAgentRunSeconds updates an agent's run_seconds wall-clock budget (0 = unlimited).
func (s *agentStore) SetAgentRunSeconds(key string, runSecs int) error {
	if runSecs < 0 {
		runSecs = 0
	}
	_, err := s.db.Exec(`UPDATE agents SET run_seconds=$1 WHERE key=$2`, runSecs, key)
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
	_, err := s.db.Exec(`UPDATE agents SET trigger_run_mode=$1, trigger_merge_mode=$2, trigger_max_parallel=$3 WHERE key=$4`,
		runMode, mergeMode, maxParallel, key)
	return err
}

type PromptVar struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Example     string `json:"example"`
	Source      string `json:"source"`
}

func (s *agentStore) PromptVars(agentID int64) ([]PromptVar, error) {
	rows, err := s.db.Query(`SELECT var_name,COALESCE(description,''),COALESCE(example,''),source FROM agent_prompt_vars WHERE agent_id=$1 ORDER BY var_name`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PromptVar{}
	for rows.Next() {
		var v PromptVar
		if err := rows.Scan(&v.Name, &v.Description, &v.Example, &v.Source); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// CurrentPrompt returns the agent's active template text ("" if none set yet).
func (s *agentStore) CurrentPrompt(agentID int64) (string, error) {
	var tmpl sql.NullString
	err := s.db.QueryRow(`SELECT p.template_text FROM agents a JOIN agent_prompts p ON p.id=a.current_prompt_id WHERE a.id=$1`, agentID).Scan(&tmpl)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return tmpl.String, err
}

// SeedPromptIfEmpty writes the code-default template as the agent's first prompt
// version ONLY when it has none yet (current_prompt_id IS NULL). Mirrors
// SeedTool's first-insert-only philosophy: a user's edited prompt is never
// clobbered on restart. Idempotent — a no-op once any version exists.
func (s *agentStore) SeedPromptIfEmpty(agentID int64, tmpl string) error {
	var cur sql.NullInt64
	if err := s.db.QueryRow(`SELECT current_prompt_id FROM agents WHERE id=$1`, agentID).Scan(&cur); err != nil {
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
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var ver int
	if err := tx.QueryRow(`SELECT COALESCE(max(version),0)+1 FROM agent_prompts WHERE agent_id=$1`, agentID).Scan(&ver); err != nil {
		return 0, err
	}
	var pid int64
	if err := tx.QueryRow(`INSERT INTO agent_prompts(agent_id,version,template_text,note,updated_by) VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,'')) RETURNING id`,
		agentID, ver, template, note, by).Scan(&pid); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE agents SET current_prompt_id=$1 WHERE id=$2`, pid, agentID); err != nil {
		return 0, err
	}
	return ver, tx.Commit()
}

type PromptVersion struct {
	Version   int       `json:"version"`
	Template  string    `json:"template_text"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"ts"`
}

func (s *agentStore) ListPromptVersions(agentID int64) ([]PromptVersion, error) {
	rows, err := s.db.Query(`SELECT version,template_text,COALESCE(note,''),created_at FROM agent_prompts WHERE agent_id=$1 ORDER BY version DESC`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PromptVersion{}
	for rows.Next() {
		var v PromptVersion
		if err := rows.Scan(&v.Version, &v.Template, &v.Note, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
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
		if _, err := tx.Core.ExecContext(ctx, `SELECT pg_advisory_xact_lock(7337741010)`); err != nil {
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
