package task

import (
	"context"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestResumeAdmissionMode(t *testing.T) {
	goals := mockcomponent.NewMockTaskGoals(t)
	s := &Scheduler{Goals: goals}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	require.Equal(t, "resume", s.resumeAdmissionMode(nil))
	require.Equal(t, "bootstrap", s.resumeAdmissionMode(admissionTask(info, LifecycleSnapshot{QueueMode: "bootstrap"})))
	require.Equal(t, "resume", s.resumeAdmissionMode(admissionTask(info, LifecycleSnapshot{FirstRunAt: 10})))

	legacy := admissionTask(info, LifecycleSnapshot{Queued: true})
	goals.EXPECT().NeedsInitialization(info.ExplorationID).Return(true).Once()
	require.Equal(t, "bootstrap", s.resumeAdmissionMode(legacy))
	goals.EXPECT().NeedsInitialization(info.ExplorationID).Return(false).Once()
	require.Equal(t, "resume", s.resumeAdmissionMode(legacy))
}

func TestBootstrapSkipsMissingOrPausedTask(t *testing.T) {
	s, _, _ := admissionFixture(t)
	s.bootstrapTask(nil)
	s.Runs.Pause("7", context.Canceled)
	s.bootstrapTask(admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{}))
	require.False(t, s.Runs.Started("7"))
}

func TestBootstrapStopsWhenDeletedDuringInitialization(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	s, _, _ := admissionFixture(t)
	goals := mockcomponent.NewMockTaskGoals(t)
	s.Goals = goals
	activity := mockcomponent.NewMockActivityWriter(t)
	s.Events.Writer = activity
	round := activity.EXPECT().Append(info, dto.ActivityEvent{
		Worker: "planner", Kind: "round", Summary: "第 0 轮目标拆解",
	}).Return(1, nil).Once()
	goals.EXPECT().Initialize(mock.Anything, info).RunAndReturn(func(ctx context.Context, _ dto.TaskInfo) []string {
		require.NoError(t, ctx.Err())
		require.True(t, s.BeginDelete(info.ID))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.NoError(t, s.Context.Err())
		return []string{"discarded"}
	}).Once().NotBefore(round)

	s.bootstrapTask(admissionTask(info, LifecycleSnapshot{}))
	require.False(t, s.Runs.Started(info.ID))
}

func TestBootstrapPublishesSummariesBeforeWakingPlanner(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	task := admissionTask(info, LifecycleSnapshot{})
	s, _, _ := admissionFixture(t)
	// Use the already-running path so Run only wakes the task.
	startIdleTask(t, s.Runs, task)
	goals := mockcomponent.NewMockTaskGoals(t)
	s.Goals = goals
	activity := mockcomponent.NewMockActivityWriter(t)
	s.Events.Writer = activity
	expect := func(kind, summary string) *mock.Call {
		return activity.EXPECT().Append(info, dto.ActivityEvent{
			Worker: "planner", Kind: kind, Summary: summary,
		}).Run(func(dto.TaskInfo, dto.ActivityEvent) {
			require.Empty(t, task.Wakeups())
		}).Return(1, nil).Once()
	}
	mock.InOrder(
		expect("round", "第 0 轮目标拆解"),
		goals.EXPECT().Initialize(s.Runs.ExecContext(s.Context, info.ID), info).Return([]string{"first", "[class] second"}).Once(),
		expect("text", "first"),
		expect("text", "[class] second"),
	)
	s.bootstrapTask(task)
	require.Len(t, task.Wakeups(), 1)
}

func TestBootstrapAdmissionClearsQueuedPauseBarrier(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{})
	s, _, _ := admissionFixture(t, task)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.Context = ctx
	s.Runs.Pause(task.TaskID(), context.Canceled)
	s.startAdmittedTask(task, "bootstrap")
	s.Runs.Users.Wait()
	require.False(t, s.Runs.IsPaused(task.TaskID()))
	require.Zero(t, s.Runs.InflightCount(task.TaskID()))
}

func TestPromotedBootstrapHoldsOperationUntilInitializationStops(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	task := admissionTask(info, LifecycleSnapshot{Status: "running", Queued: true, QueueMode: "bootstrap"})
	s, store, settings := admissionFixture(t, task)
	s.Runs.Pause("7", context.Canceled)
	settings.EXPECT().ConcurrencyLimit().Return(false, 0).Once()
	activity := mockcomponent.NewMockActivityWriter(t)
	s.Events.Writer = activity
	goals := mockcomponent.NewMockTaskGoals(t)
	s.Goals = goals
	entered := make(chan context.Context, 1)
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "running").
			Return(db.TaskAdmissionState{}, nil).Once(),
		activity.EXPECT().Append(info, dto.ActivityEvent{Worker: "planner", Kind: "round", Summary: "第 0 轮目标拆解"}).Return(1, nil).Once(),
		goals.EXPECT().Initialize(mock.Anything, info).RunAndReturn(func(ctx context.Context, _ dto.TaskInfo) []string {
			entered <- ctx
			<-ctx.Done()
			return []string{"discarded"}
		}).Once(),
	)
	s.Reconcile()
	defer s.Runs.CancelExec("7", context.Canceled)
	select {
	case ctx := <-entered:
		require.NoError(t, ctx.Err())
		require.False(t, task.LifecycleState().Queued)
		require.False(t, s.Runs.IsPaused("7"))
		require.EqualValues(t, 1, s.Runs.InflightCount("7"))
		require.True(t, s.BeginDelete("7"))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("bootstrap did not start after promotion")
	}
	s.Runs.Users.Wait()
	require.Zero(t, s.Runs.InflightCount("7"))
	require.False(t, s.Runs.Started("7"))
}
