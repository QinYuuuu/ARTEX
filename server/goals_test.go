package server

import (
	"context"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestResumeAdmissionMode(t *testing.T) {
	goals := mockcomponent.NewMockTaskGoals(t)
	s := &TaskCoordinator{goals: goals}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	require.Equal(t, "resume", s.resumeAdmissionMode(nil))
	require.Equal(t, "bootstrap", s.resumeAdmissionMode(taskWithLifecycleForTest(info, taskruntime.LifecycleSnapshot{QueueMode: "bootstrap"})))
	require.Equal(t, "resume", s.resumeAdmissionMode(taskWithLifecycleForTest(info, taskruntime.LifecycleSnapshot{FirstRunAt: 10})))

	legacy := taskWithLifecycleForTest(info, taskruntime.LifecycleSnapshot{Queued: true})
	goals.EXPECT().NeedsInitialization(info.ExplorationID).Return(true).Once()
	require.Equal(t, "bootstrap", s.resumeAdmissionMode(legacy))
	goals.EXPECT().NeedsInitialization(info.ExplorationID).Return(false).Once()
	require.Equal(t, "resume", s.resumeAdmissionMode(legacy))
}

func TestBootstrapSkipsMissingOrPausedTask(t *testing.T) {
	s := testTaskServer(t, &Runtime{ctx: t.Context()})
	s.bootstrapTask(nil)
	s.runs.Pause("7", context.Canceled)
	s.bootstrapTask(newTestHandle(dto.TaskInfo{ID: "7"}))
	require.False(t, s.runs.Started("7"))
}

func TestBootstrapStopsWhenDeletedDuringInitialization(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	s := testTaskServer(t, &Runtime{ctx: t.Context()})
	goals := mockcomponent.NewMockTaskGoals(t)
	s.goals = goals
	activity := mockcomponent.NewMockActivityWriter(t)
	s.events.Writer = activity
	round := activity.EXPECT().Append(info, dto.ActivityEvent{
		Worker: "planner", Kind: "round", Summary: "第 0 轮目标拆解",
	}).Return(1, nil).Once()
	goals.EXPECT().Initialize(mock.Anything, info).RunAndReturn(func(ctx context.Context, _ dto.TaskInfo) []string {
		require.NoError(t, ctx.Err())
		require.True(t, s.beginTaskDelete(info.ID))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.NoError(t, s.ctx.Err())
		return []string{"discarded"}
	}).Once().NotBefore(round)

	s.bootstrapTask(newTestHandle(info))
	require.False(t, s.runs.Started(info.ID))
}

func TestBootstrapPublishesSummariesBeforeWakingPlanner(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	task := newTestHandle(info)
	s := testTaskServer(t, &Runtime{ctx: t.Context()})
	// Use the already-running path so Run only wakes the task.
	startIdleTask(t, s.runs, task)
	goals := mockcomponent.NewMockTaskGoals(t)
	s.goals = goals
	activity := mockcomponent.NewMockActivityWriter(t)
	s.events.Writer = activity
	expect := func(kind, summary string) *mock.Call {
		return activity.EXPECT().Append(info, dto.ActivityEvent{
			Worker: "planner", Kind: kind, Summary: summary,
		}).Run(func(dto.TaskInfo, dto.ActivityEvent) {
			require.Empty(t, task.Wakeups())
		}).Return(1, nil).Once()
	}
	mock.InOrder(
		expect("round", "第 0 轮目标拆解"),
		goals.EXPECT().Initialize(s.runs.ExecContext(s.ctx, info.ID), info).Return([]string{"first", "[class] second"}).Once(),
		expect("text", "first"),
		expect("text", "[class] second"),
	)
	s.bootstrapTask(task)
	require.Len(t, task.Wakeups(), 1)
}
