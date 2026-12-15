package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestExplorationRuntimeLifecycleAndActiveTask(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("1",
		taskWithLifecycleForTest(dto.TaskInfo{ID: "1", ExplorationID: 10, Description: "first"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{3}}),
		newTestHandle(dto.TaskInfo{ID: "2", ExplorationID: 20}),
	)})
	cfg := s.bindForTest(t)
	exploration, err := explorationruntime.Lookup(cfg)
	require.NoError(t, err)
	chat, err := chatruntime.LookupExecution(cfg)
	require.NoError(t, err)
	agents := chat.(llmruntime.TaskChatExecution).Models
	require.Same(t, &agents.Execution, exploration.Chat)
	require.Same(t, s.models, agents.Runtime)
	queries, err := taskruntime.LookupQueries(cfg)
	require.NoError(t, err)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.registry.Resolve("1"), registry.Resolve("1"))
	task, ok := registry.ResolveExplorationTask("active")
	require.True(t, ok)
	require.Equal(t, dto.ExplorationTask{ID: "1", ExplorationID: 10, Description: "first", SourceTaskIDs: []int64{3}}, task)
	task.SourceTaskIDs[0] = 99
	require.Equal(t, []int64{3}, registry.TaskSources("1"))
	require.True(t, s.registry.SelectActive("2"))
	task, ok = registry.ResolveExplorationTask("")
	require.True(t, ok)
	require.Equal(t, "2", task.ID)
	require.EqualValues(t, 20, task.ExplorationID)
	require.False(t, queries.IsDeleting("2"))
	s.scheduler.Runs.BeginDelete("2")
	require.True(t, queries.IsDeleting("2"))
	require.NotEmpty(t, s.life.bindings)
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = explorationruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
