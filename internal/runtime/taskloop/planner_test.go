package taskloop

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestPlannerCancellationDuringDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		task := newTestHandle(dto.TaskInfo{ID: "7"})
		planner := &Planner{Resources: &Resources{Resolve: func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
			t.Error("resolved agents after cancellation")
			return nil, nil
		}}}
		done := make(chan struct{})
		go func() { defer close(done); planner.Loop(ctx, task) }()
		task.Notify()
		synctest.Wait()
		require.Empty(t, task.Wakeups())
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("planner waited for debounce after shutdown")
		}
	})
}

func TestPlannerRoundsArePerTaskAndResetOnRemoval(t *testing.T) {
	var planner Planner
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() { planner.nextPlannerRound("7") })
	}
	wg.Wait()
	require.EqualValues(t, 33, planner.nextPlannerRound("7"))
	require.EqualValues(t, 1, planner.nextPlannerRound("8"))
	planner.Forget("7")
	require.EqualValues(t, 1, planner.nextPlannerRound("7"))
	require.EqualValues(t, 2, planner.nextPlannerRound("8"))
}

func TestFinalRoundUnavailablePreservesTriggersAndRound(t *testing.T) {
	planner := &Planner{Resources: &Resources{Resolve: func(taskruntime.Handle) (*agent.Planner, *agent.Worker) { return nil, nil }}}
	task := newTestHandle(dto.TaskInfo{ID: "7"})
	task.NotifyDone(42)
	met, ready := planner.FinalRound(t.Context(), task)
	require.False(t, met)
	require.False(t, ready)
	require.Len(t, task.DrainTriggers(), 1)
	require.EqualValues(t, 1, planner.nextPlannerRound("7"))
}

func TestPlannerCompletesOnlyAfterLastIntentAndGuardedCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := dto.TaskInfo{ID: "7", ExplorationID: 70}
		task := newTestHandle(info)
		runs := taskruntime.NewRuns()
		runs.Registry = taskruntime.NewRegistry()
		runs.Registry.Write(func(w taskruntime.Writer) { w.Put(task) })
		intents := mockcomponent.NewMockTaskIntents(t)
		writer := mockcomponent.NewMockActivityWriter(t)
		planner := &Planner{Resources: &Resources{
			Runs: runs, Deadlines: &taskruntime.Deadlines{Runs: runs}, Intents: intents,
			Events:  &explorationruntime.Publisher{Writer: writer},
			Resolve: func(taskruntime.Handle) (*agent.Planner, *agent.Worker) { return &agent.Planner{}, nil },
		}}
		commits := 0
		store := mockdb.NewMockTaskStore(t)
		store.EXPECT().SetTerminalStatusGuarded(int64(7), "done").RunAndReturn(func(id int64, status string) (bool, time.Time, error) {
			if task.LifecycleState().Terminal {
				t.Error("unexpected status before commit")
			}
			commits++
			if commits == 1 {
				return false, time.Time{}, nil
			}
			return true, time.Now(), nil
		}).Twice()
		planner.Store = store
		intents.EXPECT().HasOpenGoal(int64(70)).Return(false, nil).Times(3)
		intents.EXPECT().HasActiveIntent(int64(70)).Return(true, nil).Once()
		intents.EXPECT().HasActiveIntent(int64(70)).Return(false, nil).Twice()
		writer.EXPECT().Append(info, dto.ActivityEvent{Worker: "system", Kind: "text", Summary: "目标已全部达成，直投意图已执行完毕，任务结束"}).Run(func(dto.TaskInfo, dto.ActivityEvent) {
			if !task.LifecycleState().Terminal {
				t.Error("activity published before lifecycle")
			}
		}).Return(1, nil).Once()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go planner.Loop(ctx, task)
		for i := range 3 {
			task.NotifyDone(42)
			time.Sleep(plannerDebounce + time.Millisecond)
			synctest.Wait()
			require.Equal(t, i, commits)
			require.Equal(t, i == 2, task.LifecycleState().Terminal)
			require.Zero(t, runs.InflightCount("7"))
			require.Empty(t, task.DrainTriggers())
		}
	})
}
