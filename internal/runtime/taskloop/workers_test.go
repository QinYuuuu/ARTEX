package taskloop

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func newTestHandle(info dto.TaskInfo) taskruntime.Handle {
	return taskruntime.NewHandle(info, taskruntime.LifecycleSnapshot{}, taskruntime.LLMState{}, nil)
}

func testWorkers() *Workers {
	runs := taskruntime.NewRuns()
	runs.Registry = taskruntime.NewRegistry()
	return &Workers{Resources: &Resources{Runs: runs, Deadlines: &taskruntime.Deadlines{Runs: runs}}, Control: &taskruntime.WorkControl{}}
}

func TestDetachedClaimFailureReleasesOperation(t *testing.T) {
	e := testWorkers()
	intents := mockcomponent.NewMockTaskIntents(t)
	e.Intents = intents
	e.Resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return nil, &agent.Worker{}
	}
	task := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})
	failure := errors.New("claim failed")
	intents.EXPECT().ClaimPaused(int64(70), int64(10)).Run(func(int64, int64) {
		require.EqualValues(t, 1, e.Runs.InflightCount("7"))
	}).Return(nil, failure).Once()
	err := e.RunDetachedIntent(t.Context(), task, 10, "request", "message", "resolved")
	require.ErrorIs(t, err, failure)
	require.Zero(t, e.Runs.InflightCount("7"))
	require.Empty(t, task.Wakeups())
}

// Install the barrier between the worker's initial pause check and admission.
type deletingOnRead struct {
	taskruntime.Handle
	once  sync.Once
	begin func()
}

func (h *deletingOnRead) LifecycleState() taskruntime.LifecycleState {
	h.once.Do(h.begin)
	return h.Handle.LifecycleState()
}

func TestWorkerLoopSurvivesRolledBackDeletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := testWorkers()
		task := &deletingOnRead{
			Handle: newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70}),
			begin:  func() { e.Runs.BeginDelete("7") },
		}
		e.Runs.Registry.Write(func(w taskruntime.Writer) { w.Put(task) })
		intents := mockcomponent.NewMockTaskIntents(t)
		e.Intents = intents
		e.Resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) { return nil, &agent.Worker{} }
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		intents.EXPECT().ClaimNext(int64(70), "worker").Run(func(int64, string) { cancel() }).Return(nil).Once()
		go e.Loop(ctx, task, "worker")
		synctest.Wait()
		require.True(t, e.Runs.IsDeleting("7"))
		require.Zero(t, e.Runs.InflightCount("7"))
		e.Runs.AbortDelete("7", false)
		time.Sleep(time.Second)
		synctest.Wait()
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.Zero(t, e.Runs.InflightCount("7"))
	})
}

func TestTaskPauseCauseSurvivesImmediateResume(t *testing.T) {
	e := taskruntime.NewRuns()
	task := newTestHandle(dto.TaskInfo{ID: "t1"})
	old := e.ExecContext(context.Background(), task.TaskID())
	e.Pause(task.TaskID(), agent.AbortPausedByUser)
	e.Resume(task)
	if e.IsPaused(task.TaskID()) {
		t.Fatal("resume did not clear the task pause flag")
	}
	if old.Err() == nil || !taskExecutionPaused(context.Cause(old)) {
		t.Fatalf("old execution cause=%v was not retained as a task pause", context.Cause(old))
	}
	if taskExecutionPaused(agent.AbortGoalMet) {
		t.Fatal("goal completion was misclassified as a task pause")
	}
}

func TestDeleteCancellationReturnsRunningIntentToFrontier(t *testing.T) {
	if !taskExecutionPaused(agent.AbortTaskDeleted) {
		t.Fatal("delete cancellation must settle a running intent as open so AbortDelete can resume it")
	}
	if taskExecutionPaused(agent.AbortGoalMet) {
		t.Fatal("terminal task cancellation must not reopen completed work")
	}
}

func TestPauseCancelsWithNamedCause(t *testing.T) {
	e := taskruntime.NewRuns()
	execCtx := e.ExecContext(context.Background(), "t1")
	workCtx, workCancel := context.WithCancelCause(execCtx)
	defer workCancel(nil)
	e.Pause("t1", agent.AbortPausedByUser)
	if code, _, _, _ := agent.AbortReason(workCtx); code != "paused_by_user" {
		t.Fatalf("code=%q, want paused_by_user", code)
	}
}

func TestSettleDrainAndGoalMetCausesAreDistinct(t *testing.T) {
	for _, tc := range []struct {
		cause *agent.AbortCause
		code  string
	}{
		{agent.AbortSettleDrainTimeout, "settle_drain_timeout"},
		{agent.AbortGoalMet, "goal_met"},
	} {
		e := taskruntime.NewRuns()
		ctx := e.ExecContext(context.Background(), "t1")
		e.CancelExec("t1", tc.cause)
		if code, _, _, _ := agent.AbortReason(ctx); code != tc.code {
			t.Fatalf("code=%q, want %q", code, tc.code)
		}
	}
}
