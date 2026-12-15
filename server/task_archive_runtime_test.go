package server

import (
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestRestoreTaskAppliesBarrierOnlyToRequestedHandle(t *testing.T) {
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ListTasks().Return([]*db.Task{
		{ID: 7, Paused: true, Status: "done", TimeoutSeconds: 60},
		{ID: 8, Paused: true, Status: "running"},
	}, nil).Twice()
	s := testServer(&Runtime{taskStore: store, engine: newEngine()})
	control := taskEngineControl{s: s.TaskCoordinator}
	control.RestoreTask(t.Context(), 7)
	require.True(t, s.engine.IsPaused("7"))
	require.False(t, s.engine.IsPaused("8"))
	require.False(t, s.engine.timeouts.Started("7"))
	// The first refresh also loaded 8. Reuse the same handle on its restore.
	before, ok := s.taskRegistry().LookupExact("8")
	require.True(t, ok)
	control.RestoreTask(t.Context(), 8)
	require.True(t, s.engine.IsPaused("8"))
	after, ok := s.taskRegistry().LookupExact("8")
	require.True(t, ok)
	require.Same(t, before, after)
}

func TestTaskArchiveRuntimeLifecycle(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("2",
		newTestHandle(dto.TaskInfo{ID: "1"}),
		taskWithLifecycleForTest(dto.TaskInfo{ID: "2"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}}),
	)})
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	_, signal, err := taskruntime.LookupArchives(cfg)
	require.NoError(t, err)
	require.Empty(t, signal.Wake(), "binding the runtime must not wake or start archive jobs")
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.taskRegistry().Resolve("2"), registry.Resolve("2"))
	sources := registry.TaskSources("2")
	require.Equal(t, []int64{1}, sources)
	sources[0] = 99
	require.Equal(t, []int64{1}, registry.TaskSources("2"))
	s.taskRegistry().Forget("1", 1)
	require.Empty(t, registry.TaskSources("2"))

	_, _, err = taskruntime.LookupArchiveWorker(cfg)
	require.NoError(t, err)
	s.shutdownForTest()
	_, _, err = taskruntime.LookupArchiveWorker(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupArchives(cfg)
	require.ErrorContains(t, err, "not initialized")
}
