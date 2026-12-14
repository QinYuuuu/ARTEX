package db

import (
	"context"
	"encoding/json"

	"github.com/uptrace/bun"
)

// Tool is one row of the built-in tool catalog. key + handler live in code; this
// row carries only the page-editable surface: description, parameter schema
// (structure read-only, per-param description/default editable), agent binding,
// and the on/off switch. See schema.sql §H and agent/toolcatalog.go.
type Tool struct {
	Key         string          `json:"key"`
	System      bool            `json:"system"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Enabled     bool            `json:"enabled"`
	Kind        string          `json:"kind"`     // builtin | command | script | http
	Exec        json.RawMessage `json:"exec"`     // 自定义工具执行规格(kind!=builtin)
	Deferred    bool            `json:"deferred"` // schema 延迟(走 SearchExtraTools/ExecuteExtraTool)
	Calls       int             `json:"calls"`    // runtime ledger aggregate; not stored in tools
}

const toolCols = `key, system, description, schema, agents, enabled, kind, exec, deferred`

// SeedTool inserts a built-in tool's code-defined defaults ONCE. ON CONFLICT DO
// NOTHING: an existing row (possibly edited in the UI) is never overwritten on
// startup — that's what keeps page edits from being wiped every restart. Use
// UpsertToolForce for an explicit "reset to code default".
func (d *DB) SeedTool(key, desc string, schema, agents json.RawMessage) error {
	return d.ToolSeeds().SeedTool(key, desc, schema, agents)
}

// AddAgentToToolBinding adds an agent key to the given tools' `agents` arrays if
// not already present (idempotent). Used to give the built-in Auto agent its
// default toolset on existing DBs.
func (d *DB) AddAgentToToolBinding(agentKey string, keys []string) error {
	return d.ToolSeeds().AddAgentToToolBinding(agentKey, keys)
}

// RemoveAgentFromToolBindings strips an agent key from every tool's `agents`
// JSONB array — called when a custom agent is deleted so no tool keeps a dangling
// binding. Uses jsonb `-` (remove array element) guarded by `?` (membership).
func (d *DB) RemoveAgentFromToolBindings(agentKey string) error {
	_, err := d.Exec(`UPDATE tools SET agents = agents - $1 WHERE agents ? $1`, agentKey)
	return err
}

// RemoveAgentFromTool strips one agent key from a SINGLE tool's `agents` array —
// used by one-time migrations that change a tool's default binding on existing DBs
// (SeedTool is first-insert-only, so a changed default never reaches a seeded row).
func (d *DB) RemoveAgentFromTool(agentKey, toolKey string) error {
	return d.ToolSeeds().RemoveAgentFromTool(agentKey, toolKey)
}

// UpsertToolForce overwrites a tool row with the given code-default values (used by
// the per-tool "reset" action). It resets description/schema/agents and re-enables
// the tool, but keeps system=true.
func (d *DB) UpsertToolForce(key, desc string, schema, agents json.RawMessage) error {
	return d.Tools().UpsertToolForce(context.Background(), key, desc, schema, agents)
}

// RefreshToolDefaults updates a system tool's model-facing description + schema to the
// code defaults, PRESERVING the user's agent binding + enabled flag. Used by one-time
// migrations to propagate a code schema change (SeedTool is first-insert-only, so a new
// parameter added in code otherwise never reaches an already-seeded row). No-op for
// custom tools or unknown keys.
func (d *DB) RefreshToolDefaults(key, desc string, schema json.RawMessage) error {
	return d.ToolSeeds().RefreshToolDefaults(key, desc, schema)
}

func scanTool(rows interface{ Scan(...any) error }) (*Tool, error) {
	var t Tool
	var agents []byte
	if err := rows.Scan(&t.Key, &t.System, &t.Description, &t.Schema, &agents, &t.Enabled, &t.Kind, &t.Exec, &t.Deferred); err != nil {
		return nil, err
	}
	if len(agents) > 0 {
		_ = json.Unmarshal(agents, &t.Agents)
	}
	if t.Agents == nil {
		t.Agents = []string{}
	}
	return &t, nil
}

// ListTools returns the whole tool catalog, ordered by key.
func (d *DB) ListTools() ([]*Tool, error) {
	return d.Tools().ListTools(context.Background())
}

// GetTool fetches one tool row (nil if absent).
func (d *DB) GetTool(key string) (*Tool, error) {
	return d.Tools().GetTool(context.Background(), key)
}

// CreateCustomTool inserts a user-defined tool (system=false) with an execution
// spec. Fails if the key already exists.
func (d *DB) CreateCustomTool(t *Tool) error {
	return d.Tools().CreateCustomTool(context.Background(), t)
}

// UpdateCustomTool updates a custom tool's editable fields (kind/exec/deferred +
// desc/schema/agents/enabled). Only touches system=false rows.
func (d *DB) UpdateCustomTool(t *Tool) error {
	return d.Tools().UpdateCustomTool(context.Background(), t)
}

// DeleteCustomTool removes a custom tool (system=false only; built-ins protected).
func (d *DB) DeleteCustomTool(key string) error {
	return d.Tools().DeleteCustomTool(context.Background(), key)
}

// ListCustomTools returns only the user-defined (system=false) tools.
func (d *DB) ListCustomTools() ([]*Tool, error) {
	return d.Tools().ListCustomTools()
}

// UpdateTool saves the page-editable fields. key is never changed (it is welded to
// the Go handler). system tools: the caller must keep the schema structure — only
// per-param description/default and the agent binding are meant to move.
func (d *DB) UpdateTool(key, desc string, schema, agents json.RawMessage, enabled bool) error {
	return d.Tools().UpdateTool(context.Background(), key, desc, schema, agents, enabled)
}

type toolSchemaStore interface {
	UpdateSystemToolDescriptionIfMatch(context.Context, string, string, string) error
	UpdateSystemToolSchemaIfMatch(context.Context, string, json.RawMessage, json.RawMessage) (bool, error)
	AddSystemToolSchemaProperty(context.Context, string, string, json.RawMessage) error
	ReplaceSystemToolBindings(context.Context, string, [][]string, []string) error
}

// ToolStore owns catalog persistence through the shared Bun connection pool.
type ToolStore interface {
	ListCustomTools() ([]*Tool, error)
	ListTools(context.Context) ([]*Tool, error)
	GetTool(context.Context, string) (*Tool, error)
	UpdateTool(context.Context, string, string, json.RawMessage, json.RawMessage, bool) error
	CreateCustomTool(context.Context, *Tool) error
	UpdateCustomTool(context.Context, *Tool) error
	DeleteCustomTool(context.Context, string) error
	UpsertToolForce(context.Context, string, string, json.RawMessage, json.RawMessage) error
	toolSchemaStore
	SetSetting(string, string) error
}
type toolStore struct{ db *DB }

// NewToolStore borrows the initialized shared connection.
func NewToolStore() ToolStore { return GetDB().Tools() }

func (d *DB) Tools() ToolStore {
	if d == nil {
		return nil
	}
	return &toolStore{db: d}
}

func (s *toolStore) ListTools(ctx context.Context) ([]*Tool, error) {
	rows, err := s.db.Core.NewSelect().Table("tools").ColumnExpr(toolCols).OrderExpr("key").Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Tool
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *toolStore) GetTool(ctx context.Context, key string) (*Tool, error) {
	rows, err := s.db.Core.NewSelect().Table("tools").ColumnExpr(toolCols).Where("key = ?", key).Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	return scanTool(rows)
}

func toolJSON(raw json.RawMessage, fallback string) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(fallback)
	}
	return raw
}

func (s *toolStore) UpdateTool(ctx context.Context, key, desc string, schema, agents json.RawMessage, enabled bool) error {
	_, err := s.db.Core.NewUpdate().Table("tools").Set("description = ?", desc).
		Set("schema = ?", toolJSON(schema, "{}")).Set("agents = ?", toolJSON(agents, "[]")).
		Set("enabled = ?", enabled).Where("key = ?", key).Exec(ctx)
	return err
}

func (s *toolStore) CreateCustomTool(ctx context.Context, t *Tool) error {
	agents, _ := json.Marshal(t.Agents)
	values := map[string]any{"key": t.Key, "system": false, "description": t.Description,
		"schema": toolJSON(t.Schema, "{}"), "agents": toolJSON(agents, "[]"), "enabled": t.Enabled,
		"kind": t.Kind, "exec": toolJSON(t.Exec, "{}"), "deferred": t.Deferred}
	_, err := s.db.Core.NewInsert().Model(&values).Table("tools").Exec(ctx)
	return err
}

func (s *toolStore) UpdateCustomTool(ctx context.Context, t *Tool) error {
	agents, _ := json.Marshal(t.Agents)
	_, err := s.db.Core.NewUpdate().Table("tools").Set("description = ?", t.Description).
		Set("schema = ?", toolJSON(t.Schema, "{}")).Set("agents = ?", toolJSON(agents, "[]")).
		Set("enabled = ?", t.Enabled).Set("kind = ?", t.Kind).Set("exec = ?", toolJSON(t.Exec, "{}")).
		Set("deferred = ?", t.Deferred).Where("key = ? AND system = false", t.Key).Exec(ctx)
	return err
}

func (s *toolStore) DeleteCustomTool(ctx context.Context, key string) error {
	_, err := s.db.Core.NewDelete().Table("tools").Where("key = ? AND system = false", key).Exec(ctx)
	return err
}

func (s *toolStore) UpsertToolForce(ctx context.Context, key, desc string, schema, agents json.RawMessage) error {
	values := map[string]any{"key": key, "system": true, "description": desc, "schema": toolJSON(schema, "{}"), "agents": toolJSON(agents, "[]"), "enabled": true}
	_, err := s.db.Core.NewInsert().Model(&values).Table("tools").On("CONFLICT (key) DO UPDATE").
		Set("description = EXCLUDED.description").Set("schema = EXCLUDED.schema").Set("agents = EXCLUDED.agents").Set("enabled = true").Exec(ctx)
	return err
}

func (s *toolStore) SetSetting(key, value string) error { return s.db.SetSetting(key, value) }

// UpdateSystemToolDescriptionIfMatch preserves descriptions edited since the
// original default was installed. Missing and custom tools are left untouched.
func (s *toolStore) UpdateSystemToolDescriptionIfMatch(ctx context.Context, key, previous, description string) error {
	_, err := s.db.Core.NewUpdate().Table("tools").
		Set("description = ?", description).Set("updated_at = now()").
		Where("key = ? AND system AND description = ?", key, previous).Exec(ctx)
	return err
}

// UpdateSystemToolSchemaIfMatch reports whether the expected schema was still
// current, so callers can retry a migration without overwriting concurrent edits.
func (s *toolStore) UpdateSystemToolSchemaIfMatch(ctx context.Context, key string, previous, schema json.RawMessage) (bool, error) {
	result, err := s.db.Core.NewUpdate().Table("tools").
		Set("schema = ?::jsonb", string(schema)).Set("updated_at = now()").
		Where("key = ? AND system AND schema = ?::jsonb", key, string(previous)).Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// AddSystemToolSchemaProperty adds only an absent optional property. The JSONB
// update preserves all other schema fields and any existing property definition.
func (s *toolStore) AddSystemToolSchemaProperty(ctx context.Context, key, name string, property json.RawMessage) error {
	_, err := s.db.Core.NewUpdate().Table("tools").
		Set("schema = jsonb_set(schema, ARRAY['properties', ?::text], ?::jsonb, true)", name, string(property)).
		Set("updated_at = now()").Where("key = ? AND system", key).
		Where("NOT jsonb_exists(COALESCE(schema->'properties', '{}'::jsonb), ?)", name).Exec(ctx)
	return err
}

// ReplaceSystemToolBindings replaces only a previous default list (regardless
// of ordering). Customized lists and enabled flags survive the migration.
func (s *toolStore) ReplaceSystemToolBindings(ctx context.Context, key string, previous [][]string, bindings []string) error {
	if len(previous) == 0 {
		return nil
	}
	raw, err := json.Marshal(bindings)
	if err != nil {
		return err
	}
	query := s.db.Core.NewUpdate().Table("tools").Set("agents = ?::jsonb", string(raw)).
		Where("key = ? AND system", key)
	query = query.WhereGroup(" AND ", func(q *bun.UpdateQuery) *bun.UpdateQuery {
		for _, agents := range previous {
			value, _ := json.Marshal(agents)
			q = q.WhereOr("(agents @> ?::jsonb AND jsonb_array_length(agents) = ?)", string(value), len(agents))
		}
		return q
	})
	_, err = query.Exec(ctx)
	return err
}

func (s *toolStore) ListCustomTools() ([]*Tool, error) {
	rows, err := s.db.Query(`SELECT ` + toolCols + ` FROM tools WHERE system=false ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Tool
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ToolSeedStore is the startup-only surface for installing and upgrading
// built-in tools. It shares the catalog store's connection and conditional writes.
type ToolSeedStore interface {
	SeedTool(string, string, json.RawMessage, json.RawMessage) error
	RefreshToolDefaults(string, string, json.RawMessage) error
	AddAgentToToolBinding(string, []string) error
	RemoveAgentFromTool(string, string) error
	GetTool(context.Context, string) (*Tool, error)
	toolSchemaStore
}

func NewToolSeedStore() ToolSeedStore {
	return GetDB().ToolSeeds()
}

func (pg *DB) ToolSeeds() ToolSeedStore {
	if pg == nil {
		return nil
	}
	return &toolStore{db: pg}
}

func (s *toolStore) SeedTool(key, desc string, schema, agents json.RawMessage) error {
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	if len(agents) == 0 {
		agents = json.RawMessage("[]")
	}
	_, err := s.db.Exec(`
INSERT INTO tools(key, system, description, schema, agents, enabled)
VALUES ($1, true, $2, $3, $4, true)
ON CONFLICT (key) DO NOTHING`, key, desc, schema, agents)
	return err
}

func (s *toolStore) RefreshToolDefaults(key, desc string, schema json.RawMessage) error {
	if len(schema) == 0 {
		schema = json.RawMessage("{}")
	}
	_, err := s.db.Exec(`UPDATE tools SET description=$2, schema=$3, updated_at=now() WHERE key=$1 AND system`, key, desc, schema)
	return err
}

func (s *toolStore) AddAgentToToolBinding(agentKey string, keys []string) error {
	for _, k := range keys {
		if _, err := s.db.Exec(`UPDATE tools SET agents = agents || to_jsonb($1::text) WHERE key=$2 AND NOT (agents ? $1)`, agentKey, k); err != nil {
			return err
		}
	}
	return nil
}

func (s *toolStore) RemoveAgentFromTool(agentKey, toolKey string) error {
	_, err := s.db.Exec(`UPDATE tools SET agents = agents - $1 WHERE key=$2 AND agents ? $1`, agentKey, toolKey)
	return err
}

// ToolUsage is one catalog tool invocation. It stores attribution dimensions only:
// tool arguments and results are deliberately excluded from the ledger.
type ToolUsage struct {
	ToolKey       string `json:"tool_key"`
	AgentKey      string `json:"agent_key"`
	TaskID        int64  `json:"task_id"`
	ExplorationID int64  `json:"exploration_id"`
	IntentID      int64  `json:"intent_id"`
	SessionID     string `json:"session_id"`
}

// InsertToolUsage appends one ledger row. Runtime callers treat metering as
// best-effort so a statistics failure never interrupts the tool itself.
func (s *usageStore) InsertToolUsage(u *ToolUsage) error {
	values := map[string]any{
		"tool_key":       u.ToolKey,
		"agent_key":      nullIfEmpty(u.AgentKey),
		"session_id":     nullIfEmpty(u.SessionID),
		"task_id":        nullIfZero(u.TaskID),
		"exploration_id": nullIfZero(u.ExplorationID),
		"intent_id":      nullIfZero(u.IntentID),
	}
	_, err := s.db.Core.NewInsert().Model(&values).Table("tool_usage").Exec(context.Background())
	return err
}

// ToolUsageCounts returns invocation totals keyed by catalog tool key. Entries
// without calls are absent; API callers merge the result into the tools catalog.
func (d *statisticsStoreImpl) ToolUsageCounts() (map[string]int, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	rows, err := d.db.Query(`
SELECT tool_key, COUNT(*)
FROM tool_usage
GROUP BY tool_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var calls int
		if err := rows.Scan(&key, &calls); err != nil {
			return nil, err
		}
		out[key] = calls
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
