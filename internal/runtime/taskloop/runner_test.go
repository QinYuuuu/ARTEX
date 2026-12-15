package taskloop

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func runnerFixture(t *testing.T, task taskruntime.Handle) *Runner {
	t.Helper()
	workers := testWorkers()
	workers.Runs.Registry.Write(func(w taskruntime.Writer) { w.Put(task) })
	workers.Events = &explorationruntime.Publisher{}
	return &Runner{Planner: &Planner{Resources: workers.Resources}, Workers: workers, Settings: mockcomponent.NewMockSettings(t)}
}

func TestRunnerConcurrentStartsUseOnePoolAndOnePlanner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		task := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70, TimeoutSeconds: 60})
		runner := runnerFixture(t, task)
		runner.Settings.(*mockcomponent.MockSettings).EXPECT().Workers().Return(2)
		intents := mockcomponent.NewMockTaskIntents(t)
		runner.Planner.Intents = intents
		runner.Planner.Resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
			return &agent.Planner{}, &agent.Worker{}
		}
		intents.EXPECT().HasActiveIntent(int64(70)).Return(false, nil).Once()
		for _, name := range []string{"work#1", "work#2"} {
			// The first poll is immediate, the second follows the idle delay.
			intents.EXPECT().ClaimNext(int64(70), name).Return(nil).Twice()
		}
		intents.EXPECT().HasOpenGoal(int64(70)).Return(false, nil).Once()
		intents.EXPECT().HasActiveIntent(int64(70)).Return(true, nil).Once()
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() { runner.Run(t.Context(), task) })
		}
		wg.Wait()
		synctest.Wait()
		require.True(t, runner.Planner.Runs.Started("7"))
		require.True(t, runner.Planner.Deadlines.Started("7"))
		require.NotZero(t, runner.Planner.Events.LastActivity("7"))
		time.Sleep(time.Second)
		synctest.Wait()
		runner.StopTask("7")
		require.False(t, runner.Planner.Runs.Started("7"))
		require.False(t, runner.Planner.Deadlines.Started("7"))
		require.Zero(t, runner.Planner.Events.LastActivity("7"))
		time.Sleep(2 * time.Second)
	})
}

func TestStopTaskCancelsRuntimeAndClearsLifecycleState(t *testing.T) {
	const taskID = "42"
	task := newTestHandle(dto.TaskInfo{ID: taskID, TimeoutSeconds: 60})
	runner := runnerFixture(t, task)
	e := runner.Planner.Runs
	runner.Planner.Events.Touch(taskID)
	runner.Planner.nextPlannerRound(taskID)
	e.Pause(taskID, agent.AbortPausedByUser)

	done := make(chan struct{})
	if !e.StartLoops(t.Context(), task, nil, func(ctx context.Context) {
		<-ctx.Done()
		close(done)
	}) {
		t.Fatal("failed to start task")
	}
	runner.StartDeadline(t.Context(), task)
	if !runner.Planner.Deadlines.Started(taskID) {
		t.Fatal("failed to start coordinator")
	}
	runner.StopTask(taskID)
	require.EqualValues(t, 1, runner.Planner.nextPlannerRound(taskID))

	select {
	case <-done:
	default:
		t.Fatal("task runtime was not cancelled before StopTask returned")
	}
	if e.Started(taskID) || e.IsPaused(taskID) || e.IsDeleting(taskID) {
		t.Fatalf("task lifecycle maps were not cleared: started=%v paused=%v deleting=%v",
			e.Started(taskID), e.IsPaused(taskID), e.IsDeleting(taskID))
	}
	if runner.Planner.Events.LastActivity(taskID) != 0 {
		t.Fatal("last activity state was retained")
	}
	if runner.Planner.Deadlines.Started(taskID) {
		t.Fatal("deadline coordinator state was retained")
	}
}
