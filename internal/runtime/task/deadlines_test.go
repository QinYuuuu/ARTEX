package task

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/require"
)

func deadlineFixture(t *testing.T, deadline time.Time) (*deadlines, taskstate.Handle, *mockdb.MockTaskStore) {
	t.Helper()
	task := taskstate.NewHandle(dto.TaskInfo{ID: "7", TimeoutSeconds: 60}, LifecycleSnapshot{
		Status: "running", DeadlineAt: dto.TaskUnixSeconds(&deadline),
	}, LLMState{}, nil)
	runs := newRuns()
	runs.Index = &taskstate.Index{}
	runs.Index.Write(func(w taskstate.Writer) { w.Put(task) })
	store := mockdb.NewMockTaskStore(t)
	t.Cleanup(func() { runs.StopTask(task.TaskID(), nil) })
	return &deadlines{Runs: runs, Store: store}, task, store
}

func TestDeadlinePauseDuringDrainKeepsFinalRoundIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Now())
		id := task.TaskID()
		store.EXPECT().SetTerminalStatusGuarded(int64(7), "done").Return(true, time.Now(), nil).Once()
		runs := timers.Runs
		exec := runs.ExecContext(t.Context(), id)
		require.True(t, runs.BeginTaskOperation(id))
		calls := 0
		var finalErr error
		final := func(ctx context.Context, _ taskstate.Handle) (bool, bool) {
			calls++
			finalErr = ctx.Err()
			return true, true
		}
		timers.Start(t.Context(), task, final)
		timers.Start(t.Context(), task, final)
		synctest.Wait()
		require.True(t, timers.IsSettling(id))
		require.Zero(t, calls)
		paused := errors.New("pause")
		runs.Pause(id, paused)
		require.ErrorIs(t, context.Cause(exec), paused)
		runs.EndTaskOperation(id)
		time.Sleep(time.Second)
		synctest.Wait()
		require.NoError(t, finalErr)
		require.Equal(t, 1, calls)
		store.AssertNumberOfCalls(t, "SetTerminalStatusGuarded", 1)
		require.Equal(t, "done", task.LifecycleState().Status)
		require.True(t, runs.IsPaused(id))
		require.Zero(t, runs.InflightCount(id))
	})
}

func TestDeadlineHardDrainAndRevival(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Time{})
		id := task.TaskID()
		store.EXPECT().StampFirstRun(int64(7), 60).Return(time.Time{}, nil, errors.New("clock write failed")).Once()
		store.EXPECT().SetTerminalStatusGuarded(int64(7), "timeout").RunAndReturn(func(int64, string) (bool, time.Time, error) {
			return true, time.Now(), nil
		}).Twice()
		store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "timeout").Return(db.TaskAdmissionState{}, nil).Once()
		timers.Stamp(task.Info())
		require.Zero(t, timers.Deadline(task))

		first := time.Now()
		store.EXPECT().StampFirstRun(int64(7), 60).Return(first.Add(-time.Minute), &first, nil).Once()
		timers.Stamp(task.Info())
		timers.Stamp(task.Info())
		store.AssertNumberOfCalls(t, "StampFirstRun", 2)
		exec := timers.Runs.ExecContext(t.Context(), id)
		require.True(t, timers.Runs.BeginTaskOperation(id))
		final := func(context.Context, taskstate.Handle) (bool, bool) { return false, true }
		timers.Start(t.Context(), task, final)
		time.Sleep(settleDrainGrace + time.Second)
		synctest.Wait()
		require.ErrorIs(t, context.Cause(exec), apperrors.AbortSettleDrainTimeout)
		store.AssertNumberOfCalls(t, "SetTerminalStatusGuarded", 0)
		timers.Runs.EndTaskOperation(id)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		require.Equal(t, "timeout", task.LifecycleState().Status)
		require.True(t, timers.IsSettling(id))
		require.NoError(t, applyAdmission(timers.Runs.Index, store, id, "timeout", "running", false, "resume", false))
		timers.Reset(id)
		require.False(t, timers.IsSettling(id))
		require.False(t, timers.Started(id))
		require.Zero(t, timers.Deadline(task))
		next := time.Now().Add(time.Minute)
		store.EXPECT().StampFirstRun(int64(7), 60).Return(next.Add(-time.Minute), &next, nil).Once()
		timers.Stamp(task.Info())
		store.AssertNumberOfCalls(t, "StampFirstRun", 3)
		require.Equal(t, next.Unix(), timers.Deadline(task))
		timers.Start(t.Context(), task, final)
		time.Sleep(59 * time.Second)
		synctest.Wait()
		require.Equal(t, "running", task.LifecycleState().Status)
		time.Sleep(time.Second)
		synctest.Wait()
		store.AssertNumberOfCalls(t, "SetTerminalStatusGuarded", 2)
		require.Equal(t, "timeout", task.LifecycleState().Status)
	})
}

func TestDeadlineStopWhileDraining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Now())
		id := task.TaskID()
		require.True(t, timers.Runs.BeginTaskOperation(id))
		called := false
		timers.Start(t.Context(), task, func(context.Context, taskstate.Handle) (bool, bool) { called = true; return false, true })
		synctest.Wait()
		require.True(t, timers.IsSettling(id))
		timers.Runs.BeginDelete(id)
		timers.Runs.EndTaskOperation(id)
		timers.Runs.StopTask(id, func() { timers.Reset(id) })
		require.False(t, called)
		require.False(t, timers.Started(id))
		store.AssertNumberOfCalls(t, "SetTerminalStatusGuarded", 0)
	})
}

func TestDeadlineWaitsForDeleteRollbackWithoutRepeatingFinalRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Now())
		id := task.TaskID()
		store.EXPECT().SetTerminalStatusGuarded(int64(7), "done").Return(true, time.Now(), nil).Once()
		var attempts atomic.Int32
		timers.Start(t.Context(), task, func(context.Context, taskstate.Handle) (bool, bool) {
			if attempts.Add(1) == 1 {
				return false, false
			}
			timers.Runs.BeginDelete(id)
			return true, true
		})
		synctest.Wait()
		require.EqualValues(t, 1, attempts.Load())
		require.Zero(t, timers.Runs.InflightCount(id))
		time.Sleep(deadlinePollInterval)
		synctest.Wait()
		require.True(t, timers.Runs.IsDeleting(id))
		store.AssertNumberOfCalls(t, "SetTerminalStatusGuarded", 0)
		require.Zero(t, timers.Runs.InflightCount(id))
		timers.Runs.AbortDelete(id, false)
		time.Sleep(time.Second)
		synctest.Wait()
		require.EqualValues(t, 2, attempts.Load())
		store.AssertNumberOfCalls(t, "SetTerminalStatusGuarded", 1)
		require.Equal(t, "done", task.LifecycleState().Status)
	})
}
