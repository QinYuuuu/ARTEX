package task

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func deadlineFixture(t *testing.T, deadline time.Time) (*Deadlines, Handle, *writesStore) {
	t.Helper()
	task := NewHandle(dto.TaskInfo{ID: "7", TimeoutSeconds: 60}, LifecycleSnapshot{
		Status: "running", DeadlineAt: unixOrZeroTime(deadline),
	}, LLMState{}, nil)
	runs := NewRuns()
	runs.Registry = &Registry{}
	runs.Registry.Write(func(w Writer) { w.Put(task) })
	store := &writesStore{won: true}
	t.Cleanup(func() { runs.StopTask(task.TaskID(), nil) })
	return &Deadlines{Runs: runs, Store: store}, task, store
}

func TestDeadlinePauseDuringDrainKeepsFinalRoundIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Now())
		id := task.TaskID()
		runs := timers.Runs
		exec := runs.ExecContext(t.Context(), id)
		require.True(t, runs.BeginTaskOperation(id))
		calls := 0
		var finalErr error
		final := func(ctx context.Context, _ Handle) (bool, bool) {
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
		require.Equal(t, 1, store.guardedCalls)
		require.Equal(t, "done", task.LifecycleState().Status)
		require.True(t, runs.IsPaused(id))
		require.Zero(t, runs.InflightCount(id))
	})
}

func TestDeadlineHardDrainAndRevival(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Time{})
		id := task.TaskID()
		store.stampErr = errors.New("clock write failed")
		timers.Stamp(task.Info())
		require.Zero(t, timers.Deadline(task))
		store.stampErr = nil
		first := time.Now()
		store.deadline = &first
		timers.Stamp(task.Info())
		timers.Stamp(task.Info())
		require.Equal(t, 2, store.stampCalls)
		exec := timers.Runs.ExecContext(t.Context(), id)
		require.True(t, timers.Runs.BeginTaskOperation(id))
		final := func(context.Context, Handle) (bool, bool) { return false, true }
		timers.Start(t.Context(), task, final)
		time.Sleep(settleDrainGrace + time.Second)
		synctest.Wait()
		require.ErrorIs(t, context.Cause(exec), apperrors.AbortSettleDrainTimeout)
		require.Zero(t, store.guardedCalls)
		timers.Runs.EndTaskOperation(id)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		require.Equal(t, "timeout", task.LifecycleState().Status)
		require.True(t, timers.IsSettling(id))
		require.NoError(t, ApplyAdmission(timers.Runs.Registry, store, id, "timeout", "running", false, "resume", false))
		timers.Reset(id)
		require.False(t, timers.IsSettling(id))
		require.False(t, timers.Started(id))
		require.Zero(t, timers.Deadline(task))
		next := time.Now().Add(time.Minute)
		store.deadline = &next
		timers.Stamp(task.Info())
		require.Equal(t, 3, store.stampCalls)
		require.Equal(t, next.Unix(), timers.Deadline(task))
		timers.Start(t.Context(), task, final)
		time.Sleep(59 * time.Second)
		synctest.Wait()
		require.Equal(t, "running", task.LifecycleState().Status)
		time.Sleep(time.Second)
		synctest.Wait()
		require.Equal(t, 2, store.guardedCalls)
		require.Equal(t, "timeout", task.LifecycleState().Status)
	})
}

func TestDeadlineStopWhileDraining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Now())
		id := task.TaskID()
		require.True(t, timers.Runs.BeginTaskOperation(id))
		called := false
		timers.Start(t.Context(), task, func(context.Context, Handle) (bool, bool) { called = true; return false, true })
		synctest.Wait()
		require.True(t, timers.IsSettling(id))
		timers.Runs.BeginDelete(id)
		timers.Runs.EndTaskOperation(id)
		timers.Runs.StopTask(id, func() { timers.Reset(id) })
		require.False(t, called)
		require.False(t, timers.Started(id))
		require.Zero(t, store.guardedCalls)
	})
}

func TestDeadlineWaitsForDeleteRollbackWithoutRepeatingFinalRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timers, task, store := deadlineFixture(t, time.Now())
		id := task.TaskID()
		var attempts atomic.Int32
		timers.Start(t.Context(), task, func(context.Context, Handle) (bool, bool) {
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
		require.Zero(t, store.guardedCalls)
		require.Zero(t, timers.Runs.InflightCount(id))
		timers.Runs.AbortDelete(id, false)
		time.Sleep(time.Second)
		synctest.Wait()
		require.EqualValues(t, 2, attempts.Load())
		require.Equal(t, 1, store.guardedCalls)
		require.Equal(t, "done", task.LifecycleState().Status)
	})
}
