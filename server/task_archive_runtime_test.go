package server

import (
	"testing"

	archivehandler "github.com/Autumn-27/artex/api/handler/taskarchive"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveRuntimeLifecycle(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest(map[string]*Task{
		"1": {TaskInfo: dto.TaskInfo{ID: "1"}},
		"2": taskWithLifecycleForTest(&Task{TaskInfo: dto.TaskInfo{ID: "2"}}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}}),
	}, "2")})
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	for range 2 {
		_, err := archivehandler.New(cfg)
		require.NoError(t, err)
	}
	_, signal, err := taskruntime.LookupArchives(cfg)
	require.NoError(t, err)
	require.Empty(t, signal.Wake(), "constructing handlers must not wake or start archive jobs")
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
