package task

import (
	"context"
	"sync"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestBindingsLifecycle(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	registry := &taskRegistry{}
	registry.write(func(tasks registryWriter) {
		tasks.Put(fixtureHandle("1"))
		tasks.SetActive("1")
	})
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Bind(invalid, registry, nil)
		require.Error(t, err)
		_, err = Lookup(invalid)
		require.Error(t, err)
	}
	_, err := Bind(cfg, nil, nil)
	require.Error(t, err)
	var missing *taskRegistry
	_, err = Bind(cfg, missing, nil)
	require.ErrorContains(t, err, "registry is required")
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := Bind(cfg, registry, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	for range 2 {
		resolved, err := Lookup(&copy)
		require.NoError(t, err)
		require.Same(t, registry, resolved)
		require.Equal(t, fixtureHandle("1"), resolved.Resolve("active"))
	}
	_, err = Bind(cfg, NewRegistry(), nil)
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	next, err := Bind(cfg, registry, nil)
	require.NoError(t, err)
	t.Cleanup(next)
	release()
	resolved, err := Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, registry, resolved)
	require.Equal(t, fixtureHandle("1"), resolved.Resolve("active"))
}

func TestBindingsShareOnlyThePublishedRegistry(t *testing.T) {
	first, second := &taskRegistry{}, &taskRegistry{}
	for _, tc := range []struct {
		id       string
		registry *taskRegistry
	}{{"first", first}, {"alias", first}, {"second", second}} {
		cfg := &config.Config{RuntimeID: t.Name() + tc.id}
		release, err := Bind(cfg, tc.registry, nil)
		require.NoError(t, err)
		t.Cleanup(release)
		resolved, err := Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, tc.registry, resolved)
	}
	first.write(func(tasks registryWriter) { tasks.Put(fixtureHandle("1")) })
	second.read(func(tasks registryView) { require.Empty(t, tasks.List()) })
}

func TestQueryBindingsKeepEngineWithItsOwner(t *testing.T) {
	r := &taskRegistry{}
	first := &config.Config{RuntimeID: t.Name() + "1"}
	second := &config.Config{RuntimeID: t.Name() + "2"}
	release, err := Bind(first, r, queryEngine{last: 7})
	require.NoError(t, err)
	t.Cleanup(release)
	releaseOther, err := Bind(second, r, queryEngine{last: 8})
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	one, err := Lookup(first)
	require.NoError(t, err)
	two, err := Lookup(second)
	require.NoError(t, err)
	require.NotSame(t, one, two)
	r.write(func(w registryWriter) { w.Put(fixtureHandle("7")) })
	require.True(t, one.SelectActive("7"))
	require.Equal(t, "7", two.ActiveID())
	require.Zero(t, r.LastActivity("7"))
	_, err = LookupExecution(first)
	require.ErrorIs(t, err, errExecutionUnavailable)
	require.EqualValues(t, 7, one.LastActivity("7"))
	require.EqualValues(t, 8, two.LastActivity("7"))
	plain := &config.Config{RuntimeID: t.Name() + "-plain"}
	unbind, err := Bind(plain, one, nil)
	require.NoError(t, err)
	t.Cleanup(unbind)
	withoutEngine, err := Lookup(plain)
	require.NoError(t, err)
	require.Equal(t, "7", withoutEngine.ActiveID())
	require.Zero(t, withoutEngine.LastActivity("7"), "rebinding must not inherit the source engine")
	require.EqualValues(t, 7, one.LastActivity("7"))
	release()
	_, err = Lookup(first)
	require.ErrorContains(t, err, "not initialized")
	other, err := Lookup(second)
	require.NoError(t, err)
	require.Same(t, two, other)
}

func TestExecutionBindingAndRun(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	registry := &taskRegistry{}
	registry.write(func(w registryWriter) { w.Put(fixtureHandle("7")); w.SetActive("7") })
	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	runs := 0
	exec := execution{
		Context: app,
		Engine: &controlEngine{lifecycleRunner: lifecycleRunner{
			begin: func(string) (func(), bool) { return nil, false },
			run: func(ctx context.Context, h Handle) {
				require.Same(t, app, ctx)
				require.Equal(t, fixtureHandle("7"), h)
				require.True(t, registry.state().mu.TryLock())
				registry.state().mu.Unlock()
				runs++
			},
		}},
		Recovery:         mockcomponent.NewMockTaskRecovery(t),
		Intents:          mockcomponent.NewMockTaskIntents(t),
		Admission:        lifecycleAdmission{},
		RequestReconcile: func() {},
		EvictAgents:      func(string) {},
		Drain: drain{
			Chat: drainChat{}, Runs: newRuns(),
			SideQuestions: func(context.Context, string) error { return nil },
		},
	}
	_, err := bindExecution(cfg, registry, execution{})
	require.Error(t, err)
	release, err := Bind(cfg, registry, nil)
	require.NoError(t, err)
	_, err = LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = LookupGoalDecomposer(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	release()
	release, err = bindExecution(cfg, registry, exec)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = LookupGoalDecomposer(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	ops, err := LookupExecution(cfg)
	require.NoError(t, err)
	bound, err := Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, bound, ops)
	require.Same(t, registry.state(), bound.(*taskRegistry).state())
	again, err := LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, ops, again)
	require.Zero(t, runs)
	for _, id := range []string{"", "active", "007", "7"} {
		ops.RunTask(id)
	}
	require.Equal(t, 1, runs)
	// A second application shares membership and its locks, but must never
	// borrow the first application's context, runner or readiness decisions.
	otherCfg := &config.Config{RuntimeID: t.Name() + "-other"}
	otherCtx, stop := context.WithCancel(t.Context())
	defer stop()
	otherRuns := 0
	other := exec
	other.Context = otherCtx
	other.Goals = func(ctx context.Context, info dto.TaskInfo) []dto.GoalInput {
		require.Same(t, otherCtx, ctx)
		return []dto.GoalInput{{Text: info.Goal}}
	}
	var started []string
	inflight := 0
	runner := lifecycleRunner{
		begin: func(id string) (func(), bool) {
			started = append(started, id)
			inflight++
			return func() { inflight-- }, true
		},
		run: func(ctx context.Context, h Handle) {
			require.Same(t, otherCtx, ctx)
			require.NoError(t, ctx.Err())
			require.Equal(t, "7", h.TaskID())
			otherRuns++
		},
	}
	engine := queryEngine{started: true, readyFor: func(h Handle) bool { return h.TaskID() == "8" }}
	other.Engine = &controlEngine{lifecycleRunner: runner, queryEngine: engine}
	releaseOther, err := bindExecution(otherCfg, registry, other)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	decompose, err := LookupGoalDecomposer(otherCfg)
	require.NoError(t, err)
	require.Equal(t, []dto.GoalInput{{Text: "original"}}, decompose(otherCtx, dto.TaskInfo{Goal: "original"}))
	_, err = LookupGoalDecomposer(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	second, err := LookupExecution(otherCfg)
	require.NoError(t, err)
	require.NotSame(t, ops, second)
	end, ok := ops.BeginOperation("7")
	require.False(t, ok)
	require.Nil(t, end)
	end, ok = second.BeginOperation("7")
	require.True(t, ok)
	require.Equal(t, 1, inflight)
	end()
	require.Zero(t, inflight)
	created, err := second.CommitCreation(false, func() (dto.TaskInitialState, error) {
		return dto.TaskInitialState{Info: dto.TaskInfo{ID: "8"}}, nil
	})
	require.NoError(t, err)
	require.Zero(t, inflight)
	require.Equal(t, []string{"7"}, started)
	require.Equal(t, "running", created.Snapshot().Status)
	require.Equal(t, "running", second.Get("8").Status)
	require.Equal(t, "created", ops.Get("8").Status)
	require.Equal(t, "8", ops.ActiveID())
	require.Equal(t, "8", registry.ActiveID())
	ops.RunTask("7")
	second.RunTask("7")
	require.Equal(t, 2, runs)
	require.Equal(t, 1, otherRuns)
	cancel()
	release()
	_, err = LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	second, err = LookupExecution(otherCfg)
	require.NoError(t, err)
	second.RunTask("7")
	registry.Forget("7", 7)
	second.RunTask("7")
	require.Equal(t, 2, otherRuns)
	require.Equal(t, 2, runs)
}

func TestBindDoesNotInheritExecution(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	source := &taskRegistry{execution: &execution{}}
	source.write(func(w registryWriter) { w.Put(fixtureHandle("7")) })
	release, err := Bind(cfg, source, nil)
	require.NoError(t, err)
	t.Cleanup(release)

	_, err = LookupExecution(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	r, err := Lookup(cfg)
	require.NoError(t, err)
	require.True(t, r.Exists("7"))
	r.RunTask("7")
	end, ok := r.BeginOperation("7")
	require.False(t, ok)
	require.Nil(t, end)
	_, err = r.CommitCreation(false, nil)
	require.ErrorIs(t, err, errExecutionUnavailable)
	require.False(t, r.BeginDelete("7"))
	r.AbortDelete("7")
	require.ErrorIs(t, r.DrainTask(t.Context(), "7", "busy"), errExecutionUnavailable)
	r.StopExecution("7")
	require.True(t, source.Exists("7"))
}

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
