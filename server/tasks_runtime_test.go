package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTasksRuntimeLifecycleAndSnapshots(t *testing.T) {
	task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{Status: "done", SourceTaskIDs: []int64{1}})
	task.SetTaskLLMState(taskruntime.LLMState{ProfileIDs: []int64{2}})
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("7", task), ctx: t.Context(), engine: newEngine()})
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	registry, runtime, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	shared, again, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, runtime, again)
	require.Same(t, registry, shared)
	require.Equal(t, "7", s.taskRegistry().ActiveID())
	require.Len(t, runtime.List(), 1)
	snapshot := runtime.Get("7")
	require.Equal(t, "done", snapshot.Status)
	snapshot.Lifecycle.SourceTaskIDs[0] = 99
	snapshot.LLM.ProfileIDs[0] = 99
	require.Equal(t, []int64{1}, runtime.Get("7").Lifecycle.SourceTaskIDs)
	require.Equal(t, []int64{2}, runtime.Get("7").LLM.ProfileIDs)
	require.Nil(t, runtime.Get("007"))
	require.Zero(t, runtime.LastActivity("7"))
	require.False(t, s.engine.Started("7"), "binding the runtime must not start work")
	s.shutdownForTest()
	_, err = taskruntime.LookupQueries(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
}
