package server

import (
	"testing"

	archivehandler "github.com/Autumn-27/artex/api/handler/taskarchive"
	legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveRuntimeLifecycle(t *testing.T) {
	s := &Server{m: &Manager{taskRuntime: registryForTest(map[string]*Task{"2": {ID: "2", SourceTaskIDs: []int64{1}}}, "")}, ctx: t.Context(), archiveWake: make(chan struct{}, 1)}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := archivehandler.New(cfg)
		require.NoError(t, err)
	}
	require.Empty(t, s.archiveWake, "constructing handlers must not wake or start archive jobs")
	runtime, err := legacy.Get(cfg)
	require.NoError(t, err)
	require.Equal(t, []int64{1}, runtime.TaskSources("2"))
	require.Nil(t, runtime.TaskSources("missing"))
	// The adapter uses the existing buffered notification channel, including
	// its non-blocking behavior when multiple requests wake the worker.
	runtime.NotifyWorker()
	runtime.NotifyWorker()
	require.Len(t, s.archiveWake, 1)
	require.NoError(t, s.m.Close())
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
}
