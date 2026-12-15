package server

import (
	"context"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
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
	s := testServer(&Runtime{engine: newEngine(), ctx: t.Context()})
	s.startTaskEngine(nil)
	s.engine.Pause("7", context.Canceled)
	s.startTaskEngine(newTestHandle(dto.TaskInfo{ID: "7"}))
	require.False(t, s.engine.Started("7"))
}

func TestBootstrapStopsWhenDeletedDuringInitialization(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	s := testServer(&Runtime{engine: newEngine(), ctx: t.Context()})
	goals := mockcomponent.NewMockTaskGoals(t)
	s.goals = goals
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.engine.activity = activity
	round := activity.EXPECT().AppendActivity(info.ExplorationID, db.Activity{
		Worker: "planner", Kind: "round", Summary: "第 0 轮目标拆解",
	}).Return(1, nil).Once()
	goals.EXPECT().Initialize(mock.Anything, info).RunAndReturn(func(ctx context.Context, _ dto.TaskInfo) []string {
		require.NoError(t, ctx.Err())
		require.True(t, s.beginTaskDelete(info.ID))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.NoError(t, s.ctx.Err())
		return []string{"discarded"}
	}).Once().NotBefore(round)

	s.startTaskEngine(newTestHandle(info))
	require.False(t, s.engine.Started(info.ID))
}

func TestBootstrapPublishesSummariesBeforeWakingEngine(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	task := newTestHandle(info)
	s := testServer(&Runtime{engine: newEngine(), ctx: t.Context()})
	// Use the already-running path so Run only wakes the task.
	s.engine.started.Store(info.ID, true)
	goals := mockcomponent.NewMockTaskGoals(t)
	s.goals = goals
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.engine.activity = activity
	expect := func(kind, summary string) *mock.Call {
		return activity.EXPECT().AppendActivity(info.ExplorationID, db.Activity{
			Worker: "planner", Kind: kind, Summary: summary,
		}).Run(func(int64, db.Activity) {
			require.Empty(t, task.Wakeups())
		}).Return(1, nil).Once()
	}
	mock.InOrder(
		expect("round", "第 0 轮目标拆解"),
		goals.EXPECT().Initialize(s.engine.execContextFor(s.ctx, info.ID), info).Return([]string{"first", "[class] second"}).Once(),
		expect("text", "first"),
		expect("text", "[class] second"),
	)
	s.startTaskEngine(task)
	require.Len(t, task.Wakeups(), 1)
}
