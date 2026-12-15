package task

import (
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestStateNotificationsCoalesceWithoutConsumingTriggers(t *testing.T) {
	var state, other taskState
	state.NotifyDone(1) // Notification before the consumer obtains the channel.
	state.NotifyFinding(2, "finding")
	state.Notify()
	wakeups := state.Wakeups()
	require.Equal(t, wakeups, state.Wakeups())
	require.Len(t, wakeups, 1)
	<-wakeups
	require.Empty(t, wakeups)
	require.Empty(t, other.Wakeups())
	require.Nil(t, other.DrainTriggers())

	// An early-returning round consumes only wakeups. Lifecycle publication and
	// model updates must retain events until a later round explicitly drains.
	state.updateLifecycle(func(current *LifecycleSnapshot) { current.Status = "done" })
	state.SetLLMState(LLMState{ChainRevision: 1})
	state.NotifyGoal([]string{"new goal"})
	state.updateLifecycle(func(current *LifecycleSnapshot) { current.Status = "running" })
	require.Equal(t, []dto.TaskTriggerEvent{
		{Kind: "done", IntentID: 1},
		{Kind: "finding", IntentID: 2, Detail: "finding"},
		{Kind: "goal", Goals: []string{"new goal"}},
	}, state.DrainTriggers())
	require.Nil(t, state.DrainTriggers())
	require.Len(t, wakeups, 1, "draining details must not consume wakeups")
}

func TestStateNotificationInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		notify func(*taskState)
		wake   bool
		event  *dto.TaskTriggerEvent
	}{
		{"plain", (*taskState).Notify, true, nil},
		{"done", func(s *taskState) { s.NotifyDone(7) }, true, &dto.TaskTriggerEvent{Kind: "done", IntentID: 7}},
		{"done zero", func(s *taskState) { s.NotifyDone(0) }, true, nil},
		{"done negative", func(s *taskState) { s.NotifyDone(-1) }, true, nil},
		{"finding", func(s *taskState) { s.NotifyFinding(0, " detail ") }, true, &dto.TaskTriggerEvent{Kind: "finding", Detail: " detail "}},
		{"goals", func(s *taskState) { s.NotifyGoal([]string{"a", "b"}) }, true, &dto.TaskTriggerEvent{Kind: "goal", Goals: []string{"a", "b"}}},
		{"empty goals", func(s *taskState) { s.NotifyGoal(nil) }, false, nil},
		{"hints", func(s *taskState) { s.NotifyHint([]string{"a", "b"}) }, true, &dto.TaskTriggerEvent{Kind: "hint", Hints: []string{"a", "b"}}},
		{"empty hints", func(s *taskState) { s.NotifyHint([]string{}) }, false, nil},
		{"deleted", func(s *taskState) { s.NotifyGoalDeleted(" a \n") }, true, &dto.TaskTriggerEvent{Kind: "goal_deleted", Detail: "a"}},
		{"empty deleted", func(s *taskState) { s.NotifyGoalDeleted(" \n") }, false, nil},
		{"edited", func(s *taskState) { s.NotifyGoalEdited(" a ", " b ") }, true, &dto.TaskTriggerEvent{Kind: "goal_edited", OldGoal: "a", NewGoal: "b"}},
		{"empty edited", func(s *taskState) { s.NotifyGoalEdited("a", " \n") }, false, nil},
		{"cancelled", func(s *taskState) { s.NotifyCancelled(7, " summary ", " reason ") }, true, &dto.TaskTriggerEvent{Kind: "cancelled", IntentID: 7, Summary: " summary ", Detail: " reason "}},
		{"cancelled zero", func(s *taskState) { s.NotifyCancelled(0, "summary", "reason") }, true, nil},
		{"cancelled negative", func(s *taskState) { s.NotifyCancelled(-1, "summary", "reason") }, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state taskState
			tc.notify(&state)
			require.Equal(t, tc.wake, len(state.Wakeups()) == 1)
			events := state.DrainTriggers()
			if tc.event == nil {
				require.Nil(t, events)
			} else {
				require.Equal(t, []dto.TaskTriggerEvent{*tc.event}, events)
			}
			require.Nil(t, state.DrainTriggers())
		})
	}
}

func TestStateNotificationsOwnBatches(t *testing.T) {
	var state taskState
	goals, hints := []string{"goal"}, []string{"hint"}
	state.NotifyGoal(goals)
	state.NotifyHint(hints)
	goals[0], hints[0] = "changed", "changed"
	events := state.DrainTriggers()
	require.Equal(t, []dto.TaskTriggerEvent{
		{Kind: "goal", Goals: []string{"goal"}},
		{Kind: "hint", Hints: []string{"hint"}},
	}, events)
	state.NotifyGoal([]string{"next"})
	events[0].Goals[0] = "consumer edit"
	require.Equal(t, []dto.TaskTriggerEvent{{Kind: "goal", Goals: []string{"next"}}}, state.DrainTriggers())
}

func TestStateConcurrentNotificationsAndDrain(t *testing.T) {
	var state taskState
	const writers, count = 8, 100
	var wg sync.WaitGroup
	start, done := make(chan struct{}), make(chan struct{})
	channels := make(chan (<-chan struct{}), writers)
	for writer := range writers {
		wg.Go(func() {
			<-start
			for i := range count {
				state.NotifyDone(int64(writer*count + i + 1))
			}
			channels <- state.Wakeups()
		})
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	close(start)
	var events []dto.TaskTriggerEvent
	for {
		select {
		case <-state.Wakeups():
			events = append(events, state.DrainTriggers()...)
		case <-done:
			events = append(events, state.DrainTriggers()...)
			require.Len(t, events, writers*count)
			seen := make(map[int64]bool, len(events))
			for _, event := range events {
				require.Equal(t, "done", event.Kind)
				require.False(t, seen[event.IntentID], "duplicate event %d", event.IntentID)
				seen[event.IntentID] = true
			}
			for range writers {
				require.Equal(t, state.Wakeups(), <-channels)
			}
			require.Nil(t, state.DrainTriggers())
			return
		}
	}
}
