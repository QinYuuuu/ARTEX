package db

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

type MCPServer struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Transport string          `json:"transport"`
	Command   string          `json:"command,omitempty"`
	Args      json.RawMessage `json:"args"`
	Env       json.RawMessage `json:"env"`
	URL       string          `json:"url,omitempty"`
	Enabled   bool            `json:"enabled"`
	Insecure  bool            `json:"insecure"`        // http: skip TLS cert verification (self-signed servers, issue #108)
	Tools     []string        `json:"tools,omitempty"` // cached tool names (mcp_tools_cache)
}

type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// MCPStore owns MCP configuration and atomic tool-cache replacement.
type MCPStore interface {
	List(context.Context) ([]*MCPServer, error)
	ToolNames(context.Context, int64) ([]string, error)
	Tools(context.Context, int64) ([]MCPTool, error)
	SaveTools(context.Context, int64, []MCPTool) error
	Save(context.Context, *MCPServer) (int64, error)
	Delete(context.Context, int64) error
}

type mcpStore struct{ db *DB }

var _ MCPStore = (*mcpStore)(nil)

func NewMCPStore() MCPStore { return NewMCPStoreWithDB(GetDB()) }

// NewMCPStoreWithDB borrows the owner's existing pool, without opening or closing it.
func NewMCPStoreWithDB(pg *DB) MCPStore {
	if pg == nil {
		return nil
	}
	return &mcpStore{db: pg}
}

func (s *mcpStore) List(ctx context.Context) ([]*MCPServer, error) {
	rows, err := s.db.Core.NewSelect().Table("mcp_servers").
		ColumnExpr("id, name, transport, COALESCE(command,''), args, env, COALESCE(url,''), enabled, insecure").OrderExpr("id").Rows(ctx)
	if err != nil {
		return nil, err
	}
	var out []*MCPServer
	for rows.Next() {
		var m MCPServer
		var args, env []byte
		if err := rows.Scan(&m.ID, &m.Name, &m.Transport, &m.Command, &args, &env, &m.URL, &m.Enabled, &m.Insecure); err != nil {
			rows.Close()
			return nil, err
		}
		m.Args, m.Env = json.RawMessage(args), json.RawMessage(env)
		out = append(out, &m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close() // Release before the best-effort cache reads, including with a one-connection pool.
	for _, m := range out {
		m.Tools, _ = s.ToolNames(ctx, m.ID)
	}
	return out, nil
}

func (s *mcpStore) ToolNames(ctx context.Context, id int64) ([]string, error) {
	var out []string
	err := s.db.Core.NewSelect().Table("mcp_tools_cache").Column("tool_name").Where("server_id = ?", id).OrderExpr("tool_name").Scan(ctx, &out)
	return out, err
}

func (s *mcpStore) Tools(ctx context.Context, id int64) ([]MCPTool, error) {
	rows, err := s.db.Core.NewSelect().Table("mcp_tools_cache").ColumnExpr("tool_name, COALESCE(description,'')").Where("server_id = ?", id).OrderExpr("tool_name").Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPTool
	for rows.Next() {
		var t MCPTool
		if err := rows.Scan(&t.Name, &t.Description); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *mcpStore) SaveTools(ctx context.Context, id int64, tools []MCPTool) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, op Operator) error {
		if _, err := op.Core.NewDelete().Table("mcp_tools_cache").Where("server_id = ?", id).Exec(ctx); err != nil {
			return err
		}
		for _, t := range tools {
			if err := mcpTextError(t.Name, t.Description); err != nil {
				return err
			}
			values := map[string]any{"server_id": id, "tool_name": t.Name, "description": t.Description}
			if _, err := op.Core.NewInsert().Model(&values).Table("mcp_tools_cache").On("CONFLICT (server_id, tool_name) DO UPDATE").Set("description = EXCLUDED.description").Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *mcpStore) Save(ctx context.Context, m *MCPServer) (int64, error) {
	if err := mcpTextError(m.Name, m.Transport, m.Command, m.URL); err != nil {
		return 0, err
	}
	args, env := m.Args, m.Env
	if len(args) == 0 {
		args = json.RawMessage("[]")
	}
	if len(env) == 0 {
		env = json.RawMessage("{}")
	}
	if m.ID == 0 {
		var command, url *string
		if m.Command != "" {
			command = &m.Command
		}
		if m.URL != "" {
			url = &m.URL
		}
		values := map[string]any{"name": m.Name, "transport": m.Transport, "command": command, "args": args, "env": env, "url": url, "enabled": m.Enabled, "insecure": m.Insecure}
		var id int64
		err := s.db.Core.NewInsert().Model(&values).Table("mcp_servers").Returning("id").Scan(ctx, &id)
		return id, err
	}
	_, err := s.db.Core.NewUpdate().Table("mcp_servers").Set("name = ?", m.Name).Set("transport = ?", m.Transport).
		Set("command = NULLIF(?, '')", m.Command).Set("args = ?", args).Set("env = ?", env).Set("url = NULLIF(?, '')", m.URL).
		Set("enabled = ?", m.Enabled).Set("insecure = ?", m.Insecure).Where("id = ?", m.ID).Exec(ctx)
	return m.ID, err
}

func (s *mcpStore) Delete(ctx context.Context, id int64) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, op Operator) error {
		if _, err := op.Core.NewDelete().Table("agent_visibility").Where("resource_kind = ? AND resource_id = ?", "mcp", id).Exec(ctx); err != nil {
			return err
		}
		_, err := op.Core.NewDelete().Table("mcp_servers").Where("id = ?", id).Exec(ctx)
		return err
	})
}

// Legacy callers forward here until their owning business slices migrate.
func (d *DB) ListMCP() ([]*MCPServer, error) { return NewMCPStoreWithDB(d).List(context.Background()) }

func (d *DB) MCPToolNames(id int64) ([]string, error) {
	return NewMCPStoreWithDB(d).ToolNames(context.Background(), id)
}

func (d *DB) MCPToolsDetailed(id int64) ([]MCPTool, error) {
	return NewMCPStoreWithDB(d).Tools(context.Background(), id)
}

func (d *DB) SaveMCPTools(id int64, tools []MCPTool) error {
	return NewMCPStoreWithDB(d).SaveTools(context.Background(), id, tools)
}

func (d *DB) SaveMCP(m *MCPServer) (int64, error) {
	return NewMCPStoreWithDB(d).Save(context.Background(), m)
}

func (d *DB) DeleteMCP(id int64) error { return NewMCPStoreWithDB(d).Delete(context.Background(), id) }

// Preserve PostgreSQL's text rejection instead of allowing Bun's literal
// formatter to silently remove NUL bytes from a saved value.
func mcpTextError(values ...string) error {
	for _, value := range values {
		if strings.IndexByte(value, 0) >= 0 {
			return &pgconn.PgError{Severity: "ERROR", Code: "22021", Message: "invalid byte sequence for encoding \"UTF8\": 0x00"}
		}
	}
	return nil
}
