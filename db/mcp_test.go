package db_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestMCPStoreConfigurationAndCache(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewMCPStoreWithDB(pg)
	ctx := t.Context()
	id, err := store.Save(ctx, &db.MCPServer{Name: "test-mcp", Transport: "http", URL: "http://127.0.0.1", Enabled: true, Insecure: true})
	require.NoError(t, err)
	rows, err := store.List(ctx)
	require.NoError(t, err)
	var got *db.MCPServer
	for _, row := range rows {
		if row.ID == id {
			got = row
		}
	}
	require.NotNil(t, got)
	require.JSONEq(t, `[]`, string(got.Args))
	require.JSONEq(t, `{}`, string(got.Env))
	require.True(t, got.Enabled)
	require.True(t, got.Insecure)
	require.Empty(t, got.Command)
	require.Empty(t, got.Tools)
	require.NoError(t, store.SaveTools(ctx, id, []db.MCPTool{{Name: "z", Description: "last"}, {Name: "a", Description: "first"}, {Name: "z", Description: "updated"}}))
	tools, err := store.Tools(ctx, id)
	require.NoError(t, err)
	require.Equal(t, []db.MCPTool{{Name: "a", Description: "first"}, {Name: "z", Description: "updated"}}, tools)
	names, err := store.ToolNames(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, []string{"a", "z"}, names)
	got.Transport = "stdio"
	got.URL = ""
	got.Command = "local-command"
	got.Enabled = false
	got.Insecure = false
	got.Args = json.RawMessage(`["arg"]`)
	got.Env = json.RawMessage(`{"TEST":"value"}`)
	same, err := store.Save(ctx, got)
	require.NoError(t, err)
	require.Equal(t, id, same)
	rows, err = store.List(context.Background())
	require.NoError(t, err)
	for _, row := range rows {
		if row.ID == id {
			require.Equal(t, "", row.URL)
			require.Equal(t, "local-command", row.Command)
			require.JSONEq(t, string(got.Args), string(row.Args))
			require.JSONEq(t, string(got.Env), string(row.Env))
			require.False(t, row.Enabled)
			require.False(t, row.Insecure)
			require.Equal(t, []string{"a", "z"}, row.Tools)
		}
	}
	_, err = store.Save(ctx, &db.MCPServer{Name: "test-mcp", Transport: "http"})
	require.Error(t, err)
	_, err = store.Save(ctx, &db.MCPServer{Name: "bad-transport", Transport: "invalid"})
	require.Error(t, err)
	// Missing updates and deletes remain successful, as in the legacy API.
	missing := int64(999999)
	same, err = store.Save(ctx, &db.MCPServer{ID: missing, Name: "missing", Transport: "http"})
	require.NoError(t, err)
	require.Equal(t, missing, same)
	require.NoError(t, store.Delete(ctx, missing))
	// Mid-replacement failure must preserve the complete previous cache.
	err = store.SaveTools(ctx, id, []db.MCPTool{{Name: "new"}, {Name: "bad\x00name"}})
	require.Error(t, err)
	tools, err = store.Tools(ctx, id)
	require.NoError(t, err)
	require.Len(t, tools, 2)
	require.Equal(t, "a", tools[0].Name)
	require.NoError(t, store.SaveTools(context.Background(), id, nil))
	tools, err = store.Tools(ctx, id)
	require.NoError(t, err)
	require.Nil(t, tools)
	require.NoError(t, store.SaveTools(ctx, id, []db.MCPTool{{Name: "cached"}}))
	planner, err := db.NewAgentStoreWithDB(pg).GetAgentByKey("planner")
	require.NoError(t, err)
	require.NotNil(t, planner)
	require.NoError(t, db.NewVisibilityStoreWithDB(pg).ToggleVisibility(context.Background(), planner.ID, "mcp", id, true))
	require.NoError(t, store.Delete(context.Background(), id))
	var count int
	require.NoError(t, pg.Core.NewSelect().Table("agent_visibility").ColumnExpr("count(*)").Where("resource_id = ? AND resource_kind = ?", id, "mcp").Scan(ctx, &count))
	require.Zero(t, count)
	tools, err = store.Tools(ctx, id)
	require.NoError(t, err)
	require.Nil(t, tools)
	// Borrowed stores never close the shared pool.
	require.NoError(t, pg.BunDB.PingContext(ctx))
}

func TestMCPDeleteRollbackAndRequestCancellation(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewMCPStoreWithDB(pg)
	ctx := t.Context()
	id, err := store.Save(ctx, &db.MCPServer{Name: "rollback", Transport: "sse"})
	require.NoError(t, err)
	planner, err := db.NewAgentStoreWithDB(pg).GetAgentByKey("planner")
	require.NoError(t, err)
	visibility := db.NewVisibilityStoreWithDB(pg)
	require.NoError(t, visibility.ToggleVisibility(context.Background(), planner.ID, "mcp", id, true))
	_, err = pg.BunDB.DB.Exec(`CREATE TABLE mcp_delete_blocker (server_id BIGINT REFERENCES mcp_servers(id))`)
	require.NoError(t, err)
	_, err = pg.BunDB.DB.Exec(`INSERT INTO mcp_delete_blocker VALUES ($1)`, id)
	require.NoError(t, err)
	require.Error(t, store.Delete(ctx, id))
	ids, err := visibility.ResourceAgents(context.Background(), "mcp", id)
	require.NoError(t, err)
	require.Contains(t, ids, planner.ID)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, store.SaveTools(canceled, id, []db.MCPTool{{Name: "not-written"}}))
	_, err = store.List(canceled)
	require.Error(t, err)
	// Cache queries run after the listing cursor is released.
	pg.BunDB.DB.SetMaxOpenConns(1)
	_, err = store.List(ctx)
	require.NoError(t, err)
}
