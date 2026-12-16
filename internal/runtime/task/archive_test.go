package task

import (
	"context"
	"sync"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/require"
)

func TestArchiveNotificationsFollowApplicationBinding(t *testing.T) {
	registry := NewRegistry()
	bind := func(id string) (*config.Config, ArchiveSignal, func()) {
		cfg := &config.Config{RuntimeID: id}
		release, err := Bind(cfg, registry, nil)
		require.NoError(t, err)
		t.Cleanup(release)
		tasks, signal, err := LookupArchives(cfg)
		require.NoError(t, err)
		require.Same(t, registry, tasks)
		require.Empty(t, signal.Wake())
		return cfg, signal, release
	}
	cfg, first, release := bind(t.Name())
	_, second, _ := bind(t.Name() + "-other")
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(first.NotifyWorker)
	}
	wg.Wait()
	_, again, err := LookupArchives(cfg)
	require.NoError(t, err)
	require.Same(t, first, again)
	require.Len(t, again.Wake(), 1)
	require.Empty(t, second.Wake())
	<-again.Wake()
	first.NotifyWorker()
	require.Len(t, again.Wake(), 1)

	release()
	_, _, err = LookupArchives(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, replacement, _ := bind(cfg.RuntimeID)
	<-first.Wake()
	first.NotifyWorker()
	require.Empty(t, replacement.Wake())
}

func TestArchiveUsesExecutionBindingAndApplicationContext(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	s, store, _ := admissionFixture(t)
	r := &taskRegistry{data: s.Runs.Index}
	release, err := Bind(cfg, r, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	_, _, err = LookupArchiveWorker(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	release()

	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	var events []string
	step := func(name string) func(string) {
		return func(id string) {
			require.Equal(t, "7", id)
			require.True(t, r.Exists(id))
			events = append(events, name)
		}
	}
	r.state().Write(func(w taskstate.Writer) { w.Put(fixtureHandle("7")); w.SetActive("7") })
	startIdleTask(t, s.Runs, r.state().Exact("7"))
	store.EXPECT().GetTask(int64(7)).Return(&db.Task{}, nil).Once()
	recovery := mockcomponent.NewMockTaskRecovery(t)
	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "7", TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Status: "running"}},
	}, nil).Once()
	s.engine.appCtx = app
	s.engine.chat = drainChat{
		cancel: func(id string, _ error) { step("cancel")(id) },
		busy:   func(id string) bool { step("idle")(id); return false },
	}
	s.engine.evictAgents = func(id string) {
		require.False(t, s.engine.Started(id))
		step("evict")(id)
	}
	release, err = bindExecution(cfg, r, execution{Recovery: recovery, Scheduler: s})
	require.NoError(t, err)
	t.Cleanup(release)
	worker, signal, err := LookupArchiveWorker(cfg)
	require.NoError(t, err)
	_, other, err := LookupArchives(cfg)
	require.NoError(t, err)
	require.Same(t, signal, other)
	require.True(t, worker.BeginArchive("7"))
	require.True(t, s.engine.IsDeleting("7"))
	worker.AbortArchive("7")
	require.False(t, s.engine.IsDeleting("7"))
	require.True(t, worker.BeginArchive("7"))
	require.NoError(t, worker.DrainArchive(t.Context(), "7"))
	worker.ForgetArchived("7", 7)
	require.False(t, r.Exists("7"))
	require.Empty(t, r.ActiveID())
	worker.LoadRestoredTask(7)
	require.True(t, s.Deadlines.Started("7"))
	require.Equal(t, []string{"cancel", "idle", "evict"}, events)
	cancel()
	requireTaskExited(t, s.Runs, "7")
	release()
	_, _, err = LookupArchiveWorker(cfg)
	require.ErrorContains(t, err, "not initialized")
}
