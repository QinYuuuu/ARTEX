package db_test

import (
	"context"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestVisibilityStorePostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	s := db.NewVisibilityStoreWithDB(pg)
	ctx := t.Context()
	id, found, err := s.FindAgentID(ctx, "planner")
	require.NoError(t, err)
	require.True(t, found)
	_, found, err = s.FindAgentID(ctx, "missing_visibility_agent")
	require.NoError(t, err)
	require.False(t, found)
	_, _, err = s.FindAgentID(ctx, "planner\x00")
	require.Error(t, err)

	require.NoError(t, s.SetAgentVisibilityKind(ctx, id, "mcp", nil))
	require.NoError(t, s.SetAgentSkillVisibility(ctx, id, nil))
	mcp, err := s.AgentVisible(ctx, id, "mcp")
	require.NoError(t, err)
	require.Nil(t, mcp)
	skills, err := s.AgentSkillNames(ctx, id)
	require.NoError(t, err)
	require.Nil(t, skills)

	// The unique constraints make concurrent grants idempotent for both tables.
	results := make(chan error, 24)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			results <- s.ToggleVisibility(ctx, id, "mcp", 101, true)
			results <- s.ToggleSkillVisibility(ctx, id, "123", true)
		})
	}
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	agents, err := s.ResourceAgents(ctx, "mcp", 101)
	require.NoError(t, err)
	require.Equal(t, []int64{id}, agents)
	agents, err = s.SkillAgents(ctx, "123")
	require.NoError(t, err)
	require.Equal(t, []int64{id}, agents)
	// Repeated revocations remain idempotent.
	require.NoError(t, s.ToggleVisibility(ctx, id, "mcp", 101, false))
	require.NoError(t, s.ToggleSkillVisibility(ctx, id, "123", false))
	require.NoError(t, s.ToggleVisibility(ctx, id, "mcp", 101, false))
	require.NoError(t, s.ToggleSkillVisibility(ctx, id, "123", false))
	agents, err = s.ResourceAgents(ctx, "mcp", 101)
	require.NoError(t, err)
	require.Nil(t, agents)
	agents, err = s.SkillAgents(ctx, "123")
	require.NoError(t, err)
	require.Nil(t, agents)

	// Each replacement must keep all statements on its transaction connection.
	pg.BunDB.DB.SetMaxOpenConns(1)
	require.NoError(t, s.SetAgentVisibilityKind(ctx, id, "mcp", []int64{101, 102, 101}))
	require.NoError(t, s.SetAgentSkillVisibility(ctx, id, []string{"z", "123", "a", "a"}))
	mcp, err = s.AgentVisible(ctx, id, "mcp")
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{101, 102}, mcp)
	skills, err = s.AgentSkillNames(ctx, id)
	require.NoError(t, err)
	require.Equal(t, []string{"123", "a", "z"}, skills)

	// Failure after deleting and inserting part of a replacement rolls back all
	// of that replacement, preserving the old complete selection.
	_, err = pg.BunDB.DB.Exec(`ALTER TABLE agent_visibility ADD CONSTRAINT visibility_test_failure CHECK (resource_id <> 777)`)
	require.NoError(t, err)
	require.Error(t, s.SetAgentVisibilityKind(ctx, id, "mcp", []int64{103, 777}))
	mcp, err = s.AgentVisible(ctx, id, "mcp")
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{101, 102}, mcp)
	require.Error(t, s.SetAgentSkillVisibility(ctx, id, []string{"new", "bad\x00name"}))
	skills, err = s.AgentSkillNames(ctx, id)
	require.NoError(t, err)
	require.Equal(t, []string{"123", "a", "z"}, skills)
	require.Error(t, s.ToggleSkillVisibility(ctx, id, "a\x00", false))
	require.Error(t, s.ToggleVisibility(ctx, id, "mcp\x00", 101, false))
	_, err = s.SkillAgents(ctx, "a\x00")
	require.Error(t, err)

	// Retain the database's kind and Agent foreign-key constraints.
	require.Error(t, s.ToggleVisibility(ctx, id, "skill", 101, true))
	require.Error(t, s.ToggleVisibility(ctx, -1, "mcp", 101, true))
	require.Error(t, s.ToggleSkillVisibility(ctx, -1, "demo", true))

	// Resource revocation removes any per-tool rows too, as before migration.
	_, err = pg.BunDB.DB.Exec(`INSERT INTO agent_visibility(agent_id,resource_kind,resource_id,mcp_tool_name,enabled) VALUES ($1,'mcp',101,'named-tool',true)`, id)
	require.NoError(t, err)
	require.NoError(t, s.ToggleVisibility(ctx, id, "mcp", 101, false))
	agents, err = s.ResourceAgents(ctx, "mcp", 101)
	require.NoError(t, err)
	require.Empty(t, agents)

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, s.SetAgentVisibilityKind(canceled, id, "mcp", nil))
	require.Error(t, s.SetAgentSkillVisibility(canceled, id, nil))
	_, err = s.ResourceAgents(canceled, "mcp", 102)
	require.Error(t, err)
	_, err = s.SkillAgents(canceled, "123")
	require.Error(t, err)
	mcp, err = s.AgentVisible(ctx, id, "mcp")
	require.NoError(t, err)
	require.Equal(t, []int64{102}, mcp)

	// Reconstructing a store cannot reset state or take ownership of the pool.
	skills, err = s.AgentSkillNames(ctx, id)
	require.NoError(t, err)
	require.Equal(t, []string{"123", "a", "z"}, skills)
	require.NoError(t, pg.BunDB.PingContext(ctx))
}
