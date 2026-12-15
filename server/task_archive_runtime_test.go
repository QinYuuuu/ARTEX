package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveRuntimeLifecycle(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("2",
		newTestHandle(dto.TaskInfo{ID: "1"}),
		taskWithLifecycleForTest(dto.TaskInfo{ID: "2"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}}),
	)})
	cfg := s.bindForTest(t)
	_, signal, err := taskruntime.LookupArchives(cfg)
	require.NoError(t, err)
	require.Empty(t, signal.Wake(), "binding the runtime must not wake or start archive jobs")
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.registry.Resolve("2"), registry.Resolve("2"))
	sources := registry.TaskSources("2")
	require.Equal(t, []int64{1}, sources)
	sources[0] = 99
	require.Equal(t, []int64{1}, registry.TaskSources("2"))
	s.registry.Forget("1", 1)
	require.Empty(t, registry.TaskSources("2"))

	_, _, err = taskruntime.LookupArchiveWorker(cfg)
	require.NoError(t, err)
	s.shutdownForTest()
	_, _, err = taskruntime.LookupArchiveWorker(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupArchives(cfg)
	require.ErrorContains(t, err, "not initialized")
}
