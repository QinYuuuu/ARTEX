package server

import (
	"testing"

	archivehandler "github.com/Autumn-27/artex/api/handler/taskarchive"
	legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveRuntimeLifecycle(t *testing.T) {
	m := &Manager{taskRuntime: registryForTest(map[string]*Task{
		"1": {ID: "1"},
		"2": {ID: "2", SourceTaskIDs: []int64{1}},
	}, "2")}
	s := &Server{m: m, ctx: t.Context(), archiveWake: make(chan struct{}, 1)}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := archivehandler.New(cfg)
		require.NoError(t, err)
	}
	require.Empty(t, s.archiveWake, "constructing handlers must not wake or start archive jobs")
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.m.ResolveTask("2"), registry.Resolve("2"))
	sources := registry.TaskSources("2")
	require.Equal(t, []int64{1}, sources)
	sources[0] = 99
	require.Equal(t, []int64{1}, registry.TaskSources("2"))
	s.m.taskRegistry().Forget("1", 1)
	require.Empty(t, registry.TaskSources("2"))

	runtime, err := legacy.Get(cfg)
	require.NoError(t, err)
	// The adapter uses the existing buffered notification channel, including
	// its non-blocking behavior when multiple requests wake the worker.
	runtime.NotifyWorker()
	runtime.NotifyWorker()
	require.Len(t, s.archiveWake, 1)
	require.NoError(t, s.m.Close())
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
