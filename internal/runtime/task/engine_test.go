package task

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/require"
)

func testEngine() *engine {
	pool := testWorkers()
	pool.resources.Events = &explorationruntime.Publisher{}
	pool.resources.Resolve = func(taskstate.Handle) (*agent.Planner, *agent.Worker) { return nil, nil }
	return &engine{
		evictAgents: func(string) {},
		resources:   pool.resources, control: pool.control, globalReady: func() bool { return false },
		planner: &planner{resources: pool.resources}, workers: pool,
	}
}

func TestEngineActivityUsesCapturedTaskAndExploration(t *testing.T) {
	// A caller can wrap a handle without depending on its private implementation.
	type wrapped struct{ taskstate.Handle }
	task := &wrapped{newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})}
	other := newTestHandle(dto.TaskInfo{ID: "8", ExplorationID: 80})
	control := testEngine()
	registry := &taskRegistry{data: control.resources.Runs.Index}
	registry.state().Write(func(w taskstate.Writer) { w.Put(task); w.Put(other); w.SetActive("7") })
	store := mockdb.NewMockExplorationActivityStore(t)
	store.EXPECT().AppendActivity(task.Info().ExplorationID, db.Activity{Kind: "text", Summary: "event"}).Return(int64(42), nil).Once()
	control.resources.Events.Activities = store
	events, unsubscribe := control.resources.Events.Subscribe("7")
	defer unsubscribe()
	captured := registry.state().Resolve("active")
	require.True(t, registry.SelectActive("8"))

	result := control.resources.emitActivity(captured, Activity{Kind: "text", Summary: "event"})
	require.EqualValues(t, 42, result.ID)
	require.Len(t, events, 1)
	require.Equal(t, result.ID, (<-events).ID)
	require.NotZero(t, control.resources.Events.LastActivity("7"))
	require.Zero(t, control.resources.Events.LastActivity("8"))
}

func TestEngineReadyForTaskOverride(t *testing.T) {
	t.Parallel()
	e := testEngine()
	e.globalReady = func() bool { return false }
	if e.Ready() {
		t.Fatal("engine without a global provider must not be globally ready")
	}
	e.resources.Resolve = func(taskstate.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("task-specific provider chain must make that task ready")
	}
}

func TestAuthoritativeTaskResolverDoesNotFallBackWhenChainUnavailable(t *testing.T) {
	t.Parallel()
	e := testEngine()
	e.globalReady = func() bool { return true }
	e.resources.Resolve = func(taskstate.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("an available authoritative chain should make the task ready")
	}
	e.resources.Resolve = func(taskstate.Handle) (*agent.Planner, *agent.Worker) {
		return nil, nil
	}
	if e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("unavailable authoritative task chain must not fall back to global provider")
	}
}

func TestControlKeepsPauseCauseAndSharedState(t *testing.T) {
	for _, tc := range []struct {
		cause PauseCause
		want  error
	}{
		{PauseByUser, agent.AbortPausedByUser},
		{PauseByOrchestrator, agent.AbortPausedByOrchestrator},
		{PauseOnReload, agent.AbortPausedOnReload},
	} {
		control := testEngine()
		runs := control.workers.resources.Runs
		ctx := runs.ExecContext(t.Context(), "7")
		control.Pause("7", tc.cause)
		require.True(t, runs.IsPaused("7"))
		require.ErrorIs(t, context.Cause(ctx), tc.want)
	}
}

func TestSchedulerSharesEngineWithTaskQueries(t *testing.T) {
	e := testEngine()
	registry := &taskRegistry{data: e.resources.Runs.Index}
	s := &scheduler{engine: e}
	task := newTestHandle(dto.TaskInfo{ID: "7"})
	registry.state().Write(func(w taskstate.Writer) { w.Put(task) })
	registry.state().Read(func(v taskstate.View) {
		require.Same(t, task, v.Get("7"))
	})

	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := Bind(cfg, registry, s.Engine())
	require.NoError(t, err)
	t.Cleanup(release)
	reader, err := Lookup(cfg)
	require.NoError(t, err)
	observation, ok := reader.ResolveTask("7")
	require.True(t, ok)
	h, ok := reader.(*taskRegistry).state().LookupExact("7")
	require.True(t, ok)
	require.Same(t, task, h)
	e.resources.Runs.BeginLLMCall("7")
	require.EqualValues(t, 1, observation.State().ActiveCalls)
	e.resources.Runs.EndLLMCall("7")
	require.Zero(t, observation.State().ActiveCalls)
}

func runnerFixture(t *testing.T, task taskstate.Handle) *engine {
	t.Helper()
	e := testEngine()
	e.appCtx = t.Context()
	e.resources.Runs.Index.Write(func(w taskstate.Writer) { w.Put(task) })
	e.settings = mockdb.NewMockSettingsStore(t)
	return e
}

func TestRunnerConcurrentStartsUseOnePoolAndOnePlanner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		task := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70, TimeoutSeconds: 60})
		runner := runnerFixture(t, task)
		runner.settings.(*mockdb.MockSettingsStore).EXPECT().GetSetting("workers").Return("2", true, nil)
		nodes := mockdb.NewMockExplorationNodeStore(t)
		runner.resources.Nodes = nodes
		runner.resources.Resolve = func(taskstate.Handle) (*agent.Planner, *agent.Worker) {
			return &agent.Planner{}, &agent.Worker{}
		}
		nodes.EXPECT().HasActiveIntent(int64(70)).Return(false, nil).Once()
		// Each of the two workers polls immediately and once after the idle delay.
		nodes.EXPECT().Frontier(int64(70), 20).Return([]*db.Node{{ID: 9}}, nil).Times(4)
		for _, name := range []string{"work#1", "work#2"} {
			nodes.EXPECT().ClaimIntent(int64(70), int64(9), name).Return(false, nil).Twice()
		}
		nodes.EXPECT().HasOpenGoal(int64(70)).Return(false, nil).Once()
		nodes.EXPECT().HasActiveIntent(int64(70)).Return(true, nil).Once()
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() { runner.RunTask(task.TaskID()) })
		}
		wg.Wait()
		synctest.Wait()
		require.True(t, runner.Started("7"))
		require.True(t, runner.resources.Deadlines.Started("7"))
		require.NotZero(t, runner.LastActivity("7"))
		time.Sleep(time.Second)
		synctest.Wait()
		runner.StopTask("7")
		require.False(t, runner.Started("7"))
		require.False(t, runner.resources.Deadlines.Started("7"))
		require.Zero(t, runner.LastActivity("7"))
		time.Sleep(2 * time.Second)
	})
}

func TestStopTaskCancelsRuntimeAndClearsLifecycleState(t *testing.T) {
	const taskID = "42"
	task := newTestHandle(dto.TaskInfo{ID: taskID, TimeoutSeconds: 60})
	runner := runnerFixture(t, task)
	e := runner.resources.Runs
	runner.Touch(taskID)
	runner.planner.nextPlannerRound(taskID)
	e.Pause(taskID, agent.AbortPausedByUser)

	done := make(chan struct{})
	if !e.StartLoops(t.Context(), task, nil, func(ctx context.Context) {
		<-ctx.Done()
		close(done)
	}) {
		t.Fatal("failed to start task")
	}
	runner.startDeadline(task)
	if !runner.resources.Deadlines.Started(taskID) {
		t.Fatal("failed to start coordinator")
	}
	runner.StopTask(taskID)
	require.EqualValues(t, 1, runner.planner.nextPlannerRound(taskID))

	select {
	case <-done:
	default:
		t.Fatal("task runtime was not cancelled before StopTask returned")
	}
	if e.Started(taskID) || e.IsPaused(taskID) || e.IsDeleting(taskID) {
		t.Fatalf("task lifecycle maps were not cleared: started=%v paused=%v deleting=%v",
			e.Started(taskID), e.IsPaused(taskID), e.IsDeleting(taskID))
	}
	if runner.LastActivity(taskID) != 0 {
		t.Fatal("last activity state was retained")
	}
	if runner.resources.Deadlines.Started(taskID) {
		t.Fatal("deadline coordinator state was retained")
	}
}

func TestEngineOperationsRequireExactLiveTask(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	s, e, _, _ := controlFixture(t, task)
	rejected := func(id string) {
		t.Helper()
		missing := apperrors.New(apperrors.NotFound, "task not found")
		require.Equal(t, missing, e.WorkerGate(id))
		require.Equal(t, missing, e.RunDetachedIntent(t.Context(), id, 9, "request", "message", "resolved"))
		_, err := e.EmitTaskActivity(id, Activity{})
		require.Equal(t, missing, err)
		e.NotifyCancelled(id, 9, "summary", "reason")
		e.Touch(id)
		require.Zero(t, e.LastActivity(id))
	}
	for _, id := range []string{"", "active", "007", "missing"} {
		rejected(id)
	}
	require.Empty(t, task.cancelled)
	require.Zero(t, e.LastActivity("7"))
	require.NoError(t, e.WorkerGate("7"))
	e.NotifyCancelled("7", 9, "summary", "reason")
	s.Runs.Index.Forget("7", 7)
	rejected("7")
	require.Equal(t, []string{"summary/reason"}, task.cancelled)
}
