package db

import (
	"context"
	"encoding/json"
)

// ToolStore owns catalog persistence through the shared Bun connection pool.
type ToolStore interface {
	ListTools(context.Context) ([]*Tool, error)
	GetTool(context.Context, string) (*Tool, error)
	UpdateTool(context.Context, string, string, json.RawMessage, json.RawMessage, bool) error
	CreateCustomTool(context.Context, *Tool) error
	UpdateCustomTool(context.Context, *Tool) error
	DeleteCustomTool(context.Context, string) error
	UpsertToolForce(context.Context, string, string, json.RawMessage, json.RawMessage) error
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
