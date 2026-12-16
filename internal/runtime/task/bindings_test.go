package task

import (
	"context"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/lifecycle"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/stretchr/testify/require"
)

type bindingModels struct{}

func (bindingModels) Ready() bool { return false }
func (bindingModels) WorkerRetryRules() (dto.RetryRule, dto.RetryRule) {
	return dto.RetryRule{}, dto.RetryRule{}
}
func (bindingModels) EvictTask(string)                                             {}
func (bindingModels) ResolveTaskAgents(Handle) (*agent.Planner, *agent.Worker)     { return nil, nil }
func (bindingModels) DecomposeGoals(context.Context, dto.TaskInfo) []dto.GoalInput { return nil }

func TestBindExecutionSharesResourcesWithinEachApplication(t *testing.T) {
	registry := NewRegistry()
	bindApp := func(id string) Scheduler {
		cfg := &config.Config{RuntimeID: t.Name() + id}
		users := &lifecycle.Group{}
		s, release, err := BindExecution(cfg, registry, ExecutionConfig{
			Context: t.Context(), Users: users, Tasks: mockdb.NewMockTaskStore(t),
			Settings: mockcomponent.NewMockSettings(t), Recovery: mockcomponent.NewMockTaskRecovery(t),
			Intents: mockcomponent.NewMockTaskIntents(t), Events: &explorationruntime.Publisher{},
			Chat: drainChat{}, Side: siderequest.New(t.Context(), users),
			DrainSide:        func(context.Context, string) error { return nil },
			RequestReconcile: func(func()) {}, Models: bindingModels{}, Agents: bindingModels{},
		})
		require.NoError(t, err)
		t.Cleanup(release)
		r, bound, err := LookupExecution(cfg)
		require.NoError(t, err)
		require.Same(t, s, bound)
		e := s.Engine().(*engine)
		exec := r.(*taskRegistry).execution
		require.Same(t, registry, exec.Scheduler.registry)
		require.Same(t, exec.Scheduler.registry, exec.Drain.Runs.Registry)
		require.Same(t, r.(*taskRegistry).state(), exec.Scheduler.registry.state())
		require.Same(t, e, exec.Engine)
		require.Same(t, e.resources, e.planner.resources)
		require.Same(t, e.resources, e.workers.resources)
		require.Same(t, e.resources.Runs, exec.Drain.Runs)
		require.Same(t, e.resources.Deadlines, exec.Scheduler.Deadlines)
		return s
	}

	first, second := bindApp("1"), bindApp("2")
	require.True(t, first.BeginDelete("7"))
	require.True(t, first.Engine().IsDeleting("7"))
	_, ok := first.Engine().BeginOperation("7")
	require.False(t, ok)
	require.False(t, second.Engine().IsDeleting("7"))

	control := first.Engine().(*engine).workers.control
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	control.RegisterWork(42, cancel)
	require.Error(t, second.Engine().SteerWork(42, "other"))
	require.NoError(t, first.Engine().SteerWork(42, "next"))
	message, ok := control.DrainSteer(42)
	require.True(t, ok)
	require.Equal(t, "next", message)
	require.NoError(t, first.Engine().KillWork(42))
	require.ErrorIs(t, context.Cause(ctx), agent.AbortKilledByPlanner)
	_, complete := control.DetachWork(42)
	complete(nil)
}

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
	var missingEngine *engine
	_, err := Bind(cfg, registry, missingEngine)
	require.ErrorContains(t, err, "engine from the task runtime")
	_, err = Bind(cfg, nil, nil)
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
	firstEngine, secondEngine := testEngine(), testEngine()
	firstEngine.Touch(fixtureHandle("7"))
	secondEngine.Touch(fixtureHandle("8"))
	release, err := Bind(first, r, firstEngine)
	require.NoError(t, err)
	t.Cleanup(release)
	releaseOther, err := Bind(second, r, secondEngine)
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
	_, _, err = LookupExecution(first)
	require.ErrorIs(t, err, errExecutionUnavailable)
	require.NotZero(t, one.LastActivity("7"))
	require.Zero(t, two.LastActivity("7"))
	require.NotZero(t, two.LastActivity("8"))
	plain := &config.Config{RuntimeID: t.Name() + "-plain"}
	unbind, err := Bind(plain, one, nil)
	require.NoError(t, err)
	t.Cleanup(unbind)
	withoutEngine, err := Lookup(plain)
	require.NoError(t, err)
	require.Equal(t, "7", withoutEngine.ActiveID())
	require.Zero(t, withoutEngine.LastActivity("7"), "rebinding must not inherit the source engine")
	require.NotZero(t, one.LastActivity("7"))
	release()
	_, err = Lookup(first)
	require.ErrorContains(t, err, "not initialized")
	other, err := Lookup(second)
	require.NoError(t, err)
	require.Same(t, two, other)
}

func TestExecutionBindingAndRun(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	first, _, _ := admissionFixture(t, fixtureHandle("7"))
	registry := first.registry
	registry.SelectActive("7")
	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	intents := first.engine.resources.Intents.(*mockcomponent.MockTaskIntents)
	intents.EXPECT().HasActiveIntent(int64(70)).Run(func(int64) {
		require.True(t, registry.state().mu.TryLock())
		registry.state().mu.Unlock()
	}).Return(true, nil).Once()
	exec := execution{
		Context: app, Engine: first.engine, Scheduler: first,
		Recovery: mockcomponent.NewMockTaskRecovery(t), Intents: intents,
		EvictAgents: func(string) {},
		Drain: drain{
			Chat: drainChat{}, Runs: first.Runs,
			SideQuestions: func(context.Context, string) error { return nil },
		},
	}
	_, err := bindExecution(cfg, registry, execution{})
	require.Error(t, err)
	release, err := Bind(cfg, registry, nil)
	require.NoError(t, err)
	_, _, err = LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = LookupGoalDecomposer(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	release()
	release, err = bindExecution(cfg, registry, exec)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = LookupGoalDecomposer(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	ops, firstScheduler, err := LookupExecution(cfg)
	require.NoError(t, err)
	bound, err := Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, bound, ops)
	require.Same(t, registry.state(), bound.(*taskRegistry).state())
	again, sameScheduler, err := LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, ops, again)
	require.Same(t, firstScheduler, sameScheduler)
	for _, id := range []string{"", "active", "007"} {
		ops.RunTask(id)
		require.False(t, first.engine.Started("7"))
	}
	ops.RunTask("7")
	require.True(t, first.engine.Started("7"))
	// A second application shares membership and its locks, but must never
	// borrow the first application's context, runner or readiness decisions.
	otherCfg := &config.Config{RuntimeID: t.Name() + "-other"}
	otherCtx, stop := context.WithCancel(t.Context())
	defer stop()
	next, _, _ := admissionFixture(t)
	next.registry, next.Runs.Registry = registry, registry
	other := exec
	other.Scheduler, other.Engine, other.Drain.Runs = next, next.engine, next.Runs
	other.Context = otherCtx
	other.Intents = next.engine.resources.Intents
	other.Intents.(*mockcomponent.MockTaskIntents).EXPECT().HasActiveIntent(int64(70)).Return(true, nil).Once()
	next.engine.resources.Resolve = readyForAdmission
	other.Goals = func(ctx context.Context, info dto.TaskInfo) []dto.GoalInput {
		require.Same(t, otherCtx, ctx)
		return []dto.GoalInput{{Text: info.Goal}}
	}
	releaseOther, err := bindExecution(otherCfg, registry, other)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	decompose, err := LookupGoalDecomposer(otherCfg)
	require.NoError(t, err)
	require.Equal(t, []dto.GoalInput{{Text: "original"}}, decompose(otherCtx, dto.TaskInfo{Goal: "original"}))
	_, err = LookupGoalDecomposer(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	second, secondScheduler, err := LookupExecution(otherCfg)
	require.NoError(t, err)
	require.NotSame(t, ops, second)
	require.Same(t, other.Scheduler, secondScheduler)
	require.NotSame(t, firstScheduler, secondScheduler)
	require.True(t, first.BeginDelete("7"))
	end, ok := ops.BeginOperation("7")
	require.False(t, ok)
	require.Nil(t, end)
	end, ok = second.BeginOperation("7")
	require.True(t, ok)
	require.EqualValues(t, 1, next.Runs.InflightCount("7"))
	end()
	require.Zero(t, next.Runs.InflightCount("7"))
	created, err := second.CommitCreation(false, func() (dto.TaskInitialState, error) {
		return dto.TaskInitialState{Info: dto.TaskInfo{ID: "8"}}, nil
	})
	require.NoError(t, err)
	require.Zero(t, next.Runs.InflightCount("7"))
	startIdleTask(t, next.Runs, registry.exact("8"))
	require.Equal(t, "running", created.Snapshot().Status)
	require.Equal(t, "running", second.Get("8").Status)
	require.Equal(t, "created", ops.Get("8").Status)
	require.Equal(t, "8", ops.ActiveID())
	require.Equal(t, "8", registry.ActiveID())
	require.False(t, next.engine.Started("7"))
	second.RunTask("7")
	require.True(t, next.engine.Started("7"))
	cancel()
	requireTaskExited(t, first.Runs, "7")
	release()
	_, _, err = LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	second, _, err = LookupExecution(otherCfg)
	require.NoError(t, err)
	require.True(t, next.engine.Started("7"))
	next.Runs.runtimeMu.Lock()
	nextCtx := next.Runs.runtimes["7"].ctx
	next.Runs.runtimeMu.Unlock()
	require.NoError(t, nextCtx.Err())
	next.engine.StopTask("7")
	registry.Forget("7", 7)
	second.RunTask("7")
	require.False(t, next.engine.Started("7"))
}

func TestBindDoesNotInheritExecution(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	source := &taskRegistry{execution: &execution{}}
	source.write(func(w registryWriter) { w.Put(fixtureHandle("7")) })
	release, err := Bind(cfg, source, nil)
	require.NoError(t, err)
	t.Cleanup(release)

	_, _, err = LookupExecution(cfg)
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
