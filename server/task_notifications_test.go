package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskForwardsNotificationsToRuntime(t *testing.T) {
	for name, task := range map[string]*Task{
		"zero value": {},
		"loaded":     taskFromPG(&db.Task{ID: 7}, nil, nil),
	} {
		t.Run(name, func(t *testing.T) {
			var handle taskruntime.Handle = task
			handle.Notify()
			handle.NotifyGoal([]string{"goal"})
			handle.NotifyGoalDeleted("deleted")
			handle.NotifyGoalEdited("old", "new")
			handle.NotifyCancelled(3, "summary", "reason")
			require.Len(t, task.state.Wakeups(), 1)
			require.Equal(t, []dto.TaskTriggerEvent{
				{Kind: "goal", Goals: []string{"goal"}},
				{Kind: "goal_deleted", Detail: "deleted"},
				{Kind: "goal_edited", OldGoal: "old", NewGoal: "new"},
				{Kind: "cancelled", IntentID: 3, Summary: "summary", Detail: "reason"},
			}, task.state.DrainTriggers())
			require.Nil(t, task.state.DrainTriggers(), "adapter and runtime must share one queue")
		})
	}
}
