package task

import (
	"context"
	"testing"

	mockagent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/agent"
	mockassembly "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/agent/assembly"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/require"
)

type testProxy struct{}

func (testProxy) Snapshot() (string, string) { return "", "" }

func TestBindExecutionSharesResourcesWithinEachApplication(t *testing.T) {
	registry := NewRegistry()
	bindApp := func(id string) Scheduler {
		cfg := &config.Config{RuntimeID: t.Name() + id}
		users := lifecycle.New()
		settings := mockdb.NewMockSettingsStore(t)
		nodes := mockdb.NewMockExplorationNodeStore(t)
		edges := mockdb.NewMockExplorationEdgeStore(t)
		options := mockagent.NewMockAgentOptions(t)
		pending, err := PrepareExecution(registry, ExecutionConfig{
			Context: t.Context(), Users: users, Tasks: mockdb.NewMockTaskStore(t),
			Settings: settings, Nodes: nodes, Edges: edges,
			Events: &explorationruntime.Publisher{}, Options: options,
			RequestReconcile: func(func()) {}, Models: &testModels{}, Proxy: testProxy{},
		})
		require.NoError(t, err)
		_, err = Lookup(cfg)
		require.Error(t, err)
		tools := mockassembly.NewMockToolAssembler(t)
		_, _, err = pending.Bind(nil, tools)
		require.Error(t, err)
		s, release, err := pending.Bind(cfg, tools)
		require.NoError(t, err)
		require.Same(t, pending.Engine(), s.Engine())
		_, _, err = pending.Bind(cfg, nil)
		require.Error(t, err)
		r, bound, err := LookupExecution(cfg)
		require.NoError(t, err)
		require.Same(t, s, bound)
		e := s.Engine().(*engine)
		require.Same(t, tools, e.agents.assembler)
		exec := r.(*taskRegistry).execution
		require.Same(t, registry, pending.owner)
		require.Same(t, pending.owner.state(), e.resources.Runs.Index)
		require.Same(t, pending.owner.state(), e.Tasks())
		require.Same(t, r.(*taskRegistry).state(), pending.owner.state())
		require.Same(t, e, exec.Scheduler.engine)
		require.Same(t, settings, exec.Scheduler.Settings)
		require.Same(t, nodes, exec.Scheduler.Nodes)
		require.Same(t, edges, exec.Scheduler.Edges)
		require.Same(t, options, e.agents.options)
		require.Same(t, nodes, e.resources.Nodes)
		require.Same(t, settings, e.settings)
		require.Same(t, e.resources, e.agents.resources)
		require.Same(t, e.resources, e.planner.resources)
		require.Same(t, e.resources, e.workers.resources)
		require.Same(t, e.resources.Runs, exec.Scheduler.Runs)
		require.Same(t, e.resources.Deadlines, exec.Scheduler.Deadlines)
		t.Cleanup(func() {
			release()
			require.Empty(t, e.agents.tasks)
		})
		return s
	}

	first, second := bindApp("1"), bindApp("2")
	firstEngine, secondEngine := first.Engine().(*engine), second.Engine().(*engine)
	firstCache, secondCache := firstEngine.agents, secondEngine.agents
	require.Same(t, firstEngine.Tasks(), secondEngine.Tasks())
	require.NotSame(t, firstEngine.resources.Runs, secondEngine.resources.Runs)
	require.NotSame(t, firstEngine.resources.Deadlines, secondEngine.resources.Deadlines)
	task := newTestHandle(dto.TaskInfo{ID: "7"})
	firstEngine.resources.Runs.Index.Write(func(w taskstate.Writer) {
		w.Put(task)
		w.SetActive("7")
	})
	seen, found := secondEngine.Tasks().LookupExact("7")
	require.True(t, found)
	require.Same(t, task, seen)
	require.Empty(t, seen.Wakeups())
	registry.NotifyActive()
	require.Len(t, seen.Wakeups(), 1)
	require.NotSame(t, firstCache, secondCache)
	require.NotSame(t, first.Engine().Chat(), second.Engine().Chat())
	firstCache.tasks = map[string]*taskAgents{"1": {}}
	require.Empty(t, secondCache.tasks)
	require.True(t, first.BeginDelete("7"))
	require.True(t, firstEngine.IsDeleting("7"))
	_, ok := first.Engine().BeginOperation("7")
	require.False(t, ok)
	require.False(t, secondEngine.IsDeleting("7"))

	control := firstEngine.workers.control
	require.Same(t, control, firstCache.control)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	control.RegisterWork(42, cancel)
	require.Error(t, secondCache.control.SteerWork(42, "other"))
	require.NoError(t, control.SteerWork(42, "next"))
	message, ok := control.DrainSteer(42)
	require.True(t, ok)
	require.Equal(t, "next", message)
	require.NoError(t, control.KillWork(42))
	require.ErrorIs(t, context.Cause(ctx), agent.AbortKilledByPlanner)
	_, complete := control.DetachWork(42)
	complete(nil)
}

func TestExecutionRejectsMismatchedTaskStateBeforePublication(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	s, _, _ := admissionFixture(t)
	exec := execution{Scheduler: s}
	_, err := bindExecution(cfg, &taskRegistry{}, exec)
	require.ErrorContains(t, err, "registry index")
	owner := &taskRegistry{data: s.Runs.Index}
	s.Runs = newRuns()
	s.Runs.Index = owner.state()
	_, err = bindExecution(cfg, owner, exec)
	require.ErrorContains(t, err, "run state")
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestBindingsLifecycle(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	registry := &taskRegistry{}
	registry.state().Write(func(tasks taskstate.Writer) {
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
		require.Equal(t, fixtureHandle("1"), resolved.(*taskRegistry).state().Resolve("active"))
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
	require.Equal(t, fixtureHandle("1"), resolved.(*taskRegistry).state().Resolve("active"))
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
	first.state().Write(func(tasks taskstate.Writer) { tasks.Put(fixtureHandle("1")) })
	second.state().Read(func(tasks taskstate.View) { require.Empty(t, tasks.List()) })
}

func TestQueryBindingsKeepEngineWithItsOwner(t *testing.T) {
	r := &taskRegistry{}
	first := &config.Config{RuntimeID: t.Name() + "1"}
	second := &config.Config{RuntimeID: t.Name() + "2"}
	firstEngine, secondEngine := testEngine(), testEngine()
	firstEngine.resources.Events.Touch("7")
	secondEngine.resources.Events.Touch("8")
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
	r.state().Write(func(w taskstate.Writer) { w.Put(fixtureHandle("7")) })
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
	registry := &taskRegistry{data: first.Runs.Index}
	registry.SelectActive("7")
	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	nodes := first.engine.resources.Nodes.(*mockdb.MockExplorationNodeStore)
	nodes.EXPECT().HasActiveIntent(int64(70)).Run(func(int64) {
		requireMembershipUnlocked(t, registry.state())
	}).Return(true, nil).Once()
	first.engine.appCtx = app
	exec := execution{Scheduler: first}
	_, err := bindExecution(cfg, registry, execution{})
	require.Error(t, err)
	release, err := Bind(cfg, registry, nil)
	require.NoError(t, err)
	_, _, err = LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	release()
	release, err = bindExecution(cfg, registry, exec)
	require.NoError(t, err)
	t.Cleanup(release)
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
		firstScheduler.Engine().RunTask(id)
		require.False(t, first.engine.Started("7"))
	}
	firstScheduler.Engine().RunTask("7")
	require.True(t, first.engine.Started("7"))
	// A second application shares membership and its locks, but must never
	// borrow the first application's context, runner or readiness decisions.
	otherCfg := &config.Config{RuntimeID: t.Name() + "-other"}
	otherCtx, stop := context.WithCancel(t.Context())
	defer stop()
	next, nextStore, _ := admissionFixture(t)
	next.Runs.Index = registry.state()
	other := exec
	other.Scheduler = next
	next.engine.appCtx = otherCtx
	next.engine.resources.Nodes.(*mockdb.MockExplorationNodeStore).EXPECT().HasActiveIntent(int64(70)).Return(true, nil).Once()
	next.engine.resources.Resolve = readyForAdmission
	releaseOther, err := bindExecution(otherCfg, registry, other)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	second, secondScheduler, err := LookupExecution(otherCfg)
	require.NoError(t, err)
	require.NotSame(t, ops, second)
	require.Same(t, other.Scheduler, secondScheduler)
	require.NotSame(t, firstScheduler, secondScheduler)
	require.True(t, first.BeginDelete("7"))
	end, ok := firstScheduler.Engine().BeginOperation("7")
	require.False(t, ok)
	require.Nil(t, end)
	end, ok = secondScheduler.Engine().BeginOperation("7")
	require.True(t, ok)
	require.EqualValues(t, 1, next.Runs.InflightCount("7"))
	end()
	require.Zero(t, next.Runs.InflightCount("7"))
	nextStore.EXPECT().CreateTaskWithOptions("", "", db.TaskCreateOptions{}).Return(&db.Task{ID: 8}, nil).Once()
	created, err := second.(*taskRegistry).commitCreation(dto.TaskCreation{})
	require.NoError(t, err)
	require.Zero(t, next.Runs.InflightCount("7"))
	startIdleTask(t, next.Runs, registry.state().Exact("8"))
	require.Equal(t, "running", created.Snapshot().Status)
	require.Equal(t, "running", second.Get("8").Status)
	require.Equal(t, "created", ops.Get("8").Status)
	require.Equal(t, "8", ops.ActiveID())
	require.Equal(t, "8", registry.ActiveID())
	require.False(t, next.engine.Started("7"))
	secondScheduler.Engine().RunTask("7")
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
	secondScheduler.Engine().RunTask("7")
	require.False(t, next.engine.Started("7"))
}

func TestBindDoesNotInheritExecution(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	source := &taskRegistry{execution: &execution{}}
	source.state().Write(func(w taskstate.Writer) { w.Put(fixtureHandle("7")) })
	release, err := Bind(cfg, source, nil)
	require.NoError(t, err)
	t.Cleanup(release)

	_, _, err = LookupExecution(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	r, err := Lookup(cfg)
	require.NoError(t, err)
	require.True(t, r.Exists("7"))
	_, err = r.CreateAndLaunch(dto.TaskCreation{})
	require.ErrorIs(t, err, errExecutionUnavailable)
	_, _, err = LookupArchiveWorker(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	require.True(t, source.Exists("7"))
}
