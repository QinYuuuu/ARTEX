package task

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/require"
)

// Wait for cancellation of the bound application context to drain all task loops.
func requireTaskExited(t *testing.T, runs *runState, id string) {
	t.Helper()
	runs.runtimeMu.Lock()
	rt := runs.runtimes[id]
	runs.runtimeMu.Unlock()
	if rt == nil {
		t.Fatalf("task %s has no registered runtime", id)
	}
	select {
	case <-rt.closed:
	case <-time.After(time.Second):
		t.Fatalf("task %s did not stop with its application", id)
	}
}

func TestRunsAbortDeleteReopensAndWakesOnlyRunningTasks(t *testing.T) {
	runs := newRuns()
	task := taskstate.NewHandle(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{}, LLMState{}, nil)
	id := task.TaskID()
	runs.Index = &taskstate.Index{}
	runs.Index.Write(func(w taskstate.Writer) { w.Put(task) })
	exec := runs.ExecContext(t.Context(), id)
	require.True(t, runs.BeginDelete(id))
	require.ErrorIs(t, context.Cause(exec), apperrors.AbortTaskDeleted)
	runs.AbortDelete(id, true)
	require.True(t, runs.IsPaused(id))
	require.Empty(t, task.Wakeups())
	require.True(t, runs.BeginDelete(id))
	runs.AbortDelete(id, false)
	require.False(t, runs.IsPaused(id))
	require.Len(t, task.Wakeups(), 1)
	require.NoError(t, runs.ExecContext(t.Context(), id).Err())
	runs.StopTask(id, nil)
}

func TestRunsStartOnceAndDrainBeforeCleanup(t *testing.T) {
	runs := newRuns()
	task := taskstate.NewHandle(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{}, LLMState{}, nil)
	id := task.TaskID()
	var starts, exits atomic.Int32
	var wg sync.WaitGroup
	loop := func(ctx context.Context) {
		<-ctx.Done()
		exits.Add(1)
	}
	for range 16 {
		wg.Go(func() {
			runs.StartLoops(t.Context(), task, func() { starts.Add(1) }, loop, loop)
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, starts.Load())
	require.True(t, runs.Started(id))
	require.True(t, runs.BeginDelete(id))
	runs.StopTask(id, func() {
		require.EqualValues(t, 2, exits.Load())
		require.True(t, runs.IsDeleting(id))
		require.False(t, runs.BeginTaskOperation(id))
		require.False(t, runs.StartLoops(t.Context(), task, nil, loop))
	})
	require.False(t, runs.IsDeleting(id))
	require.False(t, runs.Started(id))
	require.Empty(t, runs.runtimes)
	require.Empty(t, runs.executions)
}

func TestRunsActiveLLMCallsConcurrent(t *testing.T) {
	e := newRuns()
	const taskID = "42"
	const calls = 64

	var started sync.WaitGroup
	var release sync.WaitGroup
	var finished sync.WaitGroup
	started.Add(calls)
	finished.Add(calls)
	release.Add(1)
	for range calls {
		go func() {
			defer finished.Done()
			e.BeginLLMCall(taskID)
			started.Done()
			release.Wait()
			e.EndLLMCall(taskID)
		}()
	}
	started.Wait()
	if got := e.ActiveLLMCalls(taskID); got != calls {
		t.Fatalf("active calls = %d, want %d", got, calls)
	}
	release.Done()
	finished.Wait()
	if got := e.ActiveLLMCalls(taskID); got != 0 {
		t.Fatalf("active calls after completion = %d, want 0", got)
	}

	// A defensive extra end must never expose a negative UI count.
	e.EndLLMCall(taskID)
	if got := e.ActiveLLMCalls(taskID); got != 0 {
		t.Fatalf("active calls after extra end = %d, want 0", got)
	}
}

func TestRunsDeleteBarrierRejectsNewTaskOperations(t *testing.T) {
	e := newRuns()
	const taskID = "42"

	if !e.BeginTaskOperation(taskID) {
		t.Fatal("first task operation should be admitted")
	}
	if !e.BeginDelete(taskID) {
		t.Fatal("first delete should install the barrier")
	}
	if !e.IsDeleting(taskID) {
		t.Fatal("delete barrier should be visible")
	}
	if !e.IsPaused(taskID) {
		t.Fatal("delete should temporarily pause task execution")
	}
	if e.BeginTaskOperation(taskID) {
		t.Fatal("operation started after BeginDelete returned")
	}
	if got := e.InflightCount(taskID); got != 1 {
		t.Fatalf("existing operation must remain drainable, inflight=%d", got)
	}
	e.EndTaskOperation(taskID)

	if e.BeginDelete(taskID) {
		t.Fatal("duplicate delete must not acquire the barrier")
	}
	e.AbortDelete(taskID, false)
	if e.IsPaused(taskID) {
		t.Fatal("aborted delete should restore a previously running task")
	}
	if !e.BeginTaskOperation(taskID) {
		t.Fatal("aborting deletion should reopen operation admission")
	}
	e.EndTaskOperation(taskID)
}

func TestAbortDeletePreservesExistingPause(t *testing.T) {
	e := newRuns()
	e.Pause("42", &apperrors.AbortCause{Code: "paused_by_user"})
	if !e.BeginDelete("42") {
		t.Fatal("delete barrier should be installed")
	}
	e.AbortDelete("42", true)
	if !e.IsPaused("42") {
		t.Fatal("aborted delete must preserve a pre-existing user pause")
	}
}

func TestExecContextWhilePausedCarriesRaceGuardCause(t *testing.T) {
	e := newRuns()
	e.Pause("t1", &apperrors.AbortCause{Code: "paused_by_user"})
	ctx := e.ExecContext(context.Background(), "t1")
	if ctx.Err() == nil {
		t.Fatal("paused task received a live execution context")
	}
	require.ErrorIs(t, context.Cause(ctx), apperrors.AbortPausedRaceGuard)
}

func TestResumeYieldsFreshContext(t *testing.T) {
	e := newRuns()
	old := e.ExecContext(context.Background(), "t1")
	e.Pause("t1", &apperrors.AbortCause{Code: "paused_by_user"})
	if old.Err() == nil {
		t.Fatal("Pause did not cancel old context")
	}
	e.Resume(taskstate.NewHandle(dto.TaskInfo{ID: "t1"}, LifecycleSnapshot{}, LLMState{}, nil))
	if fresh := e.ExecContext(context.Background(), "t1"); fresh.Err() != nil {
		t.Fatal("resume did not create a fresh execution context")
	}
}

func TestResumeDoesNotClearDeleteBarrier(t *testing.T) {
	e := newRuns()
	task := taskstate.NewHandle(dto.TaskInfo{ID: "t1"}, LifecycleSnapshot{}, LLMState{}, nil)
	e.BeginDelete(task.TaskID())
	e.Resume(task)
	if !e.IsPaused(task.TaskID()) {
		t.Fatal("resume cleared the pause barrier owned by task deletion")
	}
}

func TestTaskCancellationWaitsForRegisteredLoops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runs := newRuns()
		runs.Users = lifecycle.New()
		task := newTestHandle(dto.TaskInfo{ID: "7"})
		release := make(chan struct{})
		require.True(t, runs.StartLoops(t.Context(), task, nil, func(ctx context.Context) {
			<-ctx.Done()
			if context.Cause(ctx) != context.Canceled {
				t.Errorf("unexpected cancellation: %v", context.Cause(ctx))
			}
			<-release
		}))
		runs.Users.Cancel(context.Canceled)
		done := make(chan struct{})
		go func() { runs.Users.Wait(); close(done) }()
		synctest.Wait()
		require.False(t, runs.StartLoops(t.Context(), newTestHandle(dto.TaskInfo{ID: "8"}), nil))
		select {
		case <-done:
			t.Fatal("shutdown did not wait for loop cleanup")
		default:
		}
		close(release)
		<-done
	})
}

// Cancellation may already be visible when the first loop is reserved.
func TestCancelledParentStillJoinsAcceptedLoop(t *testing.T) {
	runs := newRuns()
	parent, cancel := context.WithCancel(t.Context())
	cancel()
	h := newTestHandle(dto.TaskInfo{ID: "7"})
	exited := make(chan struct{})
	require.True(t, runs.StartLoops(parent, h, nil, func(ctx context.Context) {
		<-ctx.Done()
		close(exited)
	}))
	runs.StopTask("7", nil)
	select {
	case <-exited:
	default:
		t.Fatal("stop returned before the registered loop exited")
	}
}

func TestTaskCancellationWaitsForAdditionalReservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runs := newRuns()
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()

		// A deadline coordinator can finish before the planner starts.
		var coordinators sync.Map
		rt, _ := runs.reserve(parent, "7", &coordinators, 1)
		require.NotNil(t, rt)
		rt.launch(func(context.Context) {})
		synctest.Wait()

		planner, _ := runs.reserve(parent, "7", &runs.started, 1)
		require.Same(t, rt, planner)
		cancel()
		require.False(t, rt.reserve(1))
		synctest.Wait()
		select {
		case <-rt.closed:
			t.Fatal("runtime closed before the reserved planner launched")
		default:
		}

		planner.launch(func(ctx context.Context) { <-ctx.Done() })
		<-rt.closed
		require.False(t, rt.reserve(1))
	})
}
