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
}
type toolStore struct{ db *DB }

// NewToolStore borrows the initialized shared connection.
func NewToolStore() ToolStore { return NewToolStoreWithDB(GetDB()) }

func NewToolStoreWithDB(d *DB) ToolStore {
	if d == nil {
		return nil
	}
	return &toolStore{db: d}
}

func (s *toolStore) ListTools(ctx context.Context) ([]*Tool, error) {
	return s.listTools(ctx, false)
}

func (s *toolStore) ListCustomTools() ([]*Tool, error) {
	return s.listTools(context.Background(), true)
}

func (s *toolStore) listTools(ctx context.Context, customOnly bool) ([]*Tool, error) {
	q := s.db.Core.NewSelect().Table("tools").ColumnExpr(toolCols).Order("key")
	if customOnly {
		q.Where("system = false")
	}
	rows, err := q.Rows(ctx)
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
	_, err := s.systemToolInsert(key, desc, schema, agents).On("CONFLICT (key) DO UPDATE").
		Set("description = EXCLUDED.description").Set("schema = EXCLUDED.schema").Set("agents = EXCLUDED.agents").Set("enabled = true").Exec(ctx)
	return err
}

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
	return NewToolSeedStoreWithDB(GetDB())
}

func NewToolSeedStoreWithDB(pg *DB) ToolSeedStore {
	if pg == nil {
		return nil
	}
	return &toolStore{db: pg}
}

func (s *toolStore) systemToolInsert(key, desc string, schema, agents json.RawMessage) *bun.InsertQuery {
	values := map[string]any{
		"key": key, "system": true, "description": desc, "enabled": true,
		"schema": toolJSON(schema, "{}"), "agents": toolJSON(agents, "[]"),
	}
	q := s.db.Core.NewInsert().Table("tools").Model(&values)
	if err := postgresTextError(key, desc, string(schema), string(agents)); err != nil {
		return q.Err(err)
	}
	return q
}

func (s *toolStore) SeedTool(key, desc string, schema, agents json.RawMessage) error {
	_, err := s.systemToolInsert(key, desc, schema, agents).
		On("CONFLICT (key) DO NOTHING").Exec(context.Background())
	return err
}

func (s *toolStore) RefreshToolDefaults(key, desc string, schema json.RawMessage) error {
	if err := postgresTextError(key, desc, string(schema)); err != nil {
		return err
	}
	_, err := s.db.Core.NewUpdate().Table("tools").
		Set("description = ?", desc).Set("schema = ?", toolJSON(schema, "{}")).
		Set("updated_at = now()").Where("key = ? AND system", key).Exec(context.Background())
	return err
}

func (s *toolStore) AddAgentToToolBinding(agentKey string, keys []string) error {
	// Keep the startup migration's per-key commits and retry semantics.
	for _, key := range keys {
		if err := postgresTextError(agentKey, key); err != nil {
			return err
		}
		_, err := s.db.Core.NewUpdate().Table("tools").
			Set("agents = agents || to_jsonb(?::text)", agentKey).
			Where("key = ?", key).Where("NOT jsonb_exists(agents, ?)", agentKey).
			Exec(context.Background())
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *toolStore) RemoveAgentFromTool(agentKey, toolKey string) error {
	return removeToolBindings(s.db.Core, agentKey, &toolKey)
}

func removeToolBindings(core bun.IDB, agentKey string, toolKey *string) error {
	if err := postgresTextError(agentKey); err != nil {
		return err
	}
	q := core.NewUpdate().Table("tools").Set("agents = agents - ?::text", agentKey).
		Where("jsonb_exists(agents, ?)", agentKey)
	if toolKey != nil {
		if err := postgresTextError(*toolKey); err != nil {
			return err
		}
		q.Where("key = ?", *toolKey)
	}
	_, err := q.Exec(context.Background())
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
	if d.db == nil || d.db.Core == nil {
		return nil, ErrDBUninitialized
	}
	var rows []struct {
		ToolKey string
		Calls   int
	}
	err := d.db.Core.NewSelect().Table("tool_usage").Column("tool_key").
		ColumnExpr("COUNT(*) AS calls").Group("tool_key").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.ToolKey] = row.Calls
	}
	return out, nil
}
