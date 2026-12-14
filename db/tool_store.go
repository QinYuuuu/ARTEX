package db

import (
	"context"
	"encoding/json"

	"github.com/uptrace/bun"
)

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
