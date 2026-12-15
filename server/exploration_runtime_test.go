package server

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestExplorationRuntimeLifecycleAndActiveTask(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("1",
		taskWithLifecycleForTest(dto.TaskInfo{ID: "1", ExplorationID: 10, Description: "first"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{3}}),
		newTestHandle(dto.TaskInfo{ID: "2", ExplorationID: 20}),
	), ctx: t.Context(), engine: newEngine()})
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	queries, err := taskruntime.LookupQueries(cfg)
	require.NoError(t, err)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.taskRegistry().Resolve("1"), registry.Resolve("1"))
	task, ok := registry.ResolveExplorationTask("active")
	require.True(t, ok)
	require.Equal(t, dto.ExplorationTask{ID: "1", ExplorationID: 10, Description: "first", SourceTaskIDs: []int64{3}}, task)
	task.SourceTaskIDs[0] = 99
	require.Equal(t, []int64{3}, registry.TaskSources("1"))
	require.True(t, s.taskRegistry().SelectActive("2"))
	task, ok = registry.ResolveExplorationTask("")
	require.True(t, ok)
	require.Equal(t, "2", task.ID)
	require.EqualValues(t, 20, task.ExplorationID)
	require.False(t, queries.IsDeleting("2"))
	s.engine.deleting.Store("2", true)
	require.True(t, queries.IsDeleting("2"))
	require.Len(t, s.life.releases, 1)
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = explorationruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestCreateGoalsNilTask(t *testing.T) {
	if got := (testServer(&Runtime{})).createGoals(context.Background(), nil, nil); len(got) != 0 {
		t.Fatalf("nil task produced goals: %+v", got)
	}
}
