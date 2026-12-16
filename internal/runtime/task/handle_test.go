package task

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestStateLifecycleOwnsPointersAndSlices(t *testing.T) {
	var state taskState
	category := int64(7)
	input := LifecycleSnapshot{
		Name: "task", CategoryID: &category, CategoryName: "category",
		SourceTaskIDs: []int64{1, 2}, CompanyIDs: []int64{3, 4},
	}
	state.updateLifecycle(func(current *LifecycleSnapshot) { *current = input })
	category = 99
	input.SourceTaskIDs[0], input.CompanyIDs[0] = 99, 99

	snapshot := state.SnapshotLifecycle()
	require.EqualValues(t, 7, *snapshot.CategoryID)
	require.Equal(t, []int64{1, 2}, snapshot.SourceTaskIDs)
	require.Equal(t, []int64{3, 4}, snapshot.CompanyIDs)
	*snapshot.CategoryID = 99
	snapshot.SourceTaskIDs[0], snapshot.CompanyIDs[0] = 99, 99

	var retained *LifecycleSnapshot
	state.updateLifecycle(func(current *LifecycleSnapshot) {
		retained = current
		*current.CategoryID = 8
		current.SourceTaskIDs[0] = 5
		current.CompanyIDs[0] = 6
	})
	*retained.CategoryID = 99
	retained.SourceTaskIDs[0], retained.CompanyIDs[0] = 99, 99
	fresh := state.SnapshotLifecycle()
	require.EqualValues(t, 8, *fresh.CategoryID)
	require.Equal(t, []int64{5, 2}, fresh.SourceTaskIDs)
	require.Equal(t, []int64{6, 4}, fresh.CompanyIDs)
}

func TestStateLLMRevisionsAndOwnership(t *testing.T) {
	var state taskState
	require.NotNil(t, state.TaskLLMState().ProfileIDs)
	profile, active := int64(1), int64(2)
	input := LLMState{
		ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{1, 2},
		ChainRevision: 3, FailoverState: "ready", FailoverReason: "initial",
	}
	require.True(t, state.SetLLMState(input))
	profile, active, input.ProfileIDs[0] = 99, 99, 99
	snapshot := state.TaskLLMState()
	require.EqualValues(t, 1, *snapshot.ProfileID)
	require.EqualValues(t, 2, *snapshot.ActiveID)
	require.Equal(t, []int64{1, 2}, snapshot.ProfileIDs)
	*snapshot.ProfileID, *snapshot.ActiveID, snapshot.ProfileIDs[0] = 99, 99, 99
	fresh := state.TaskLLMState()
	require.EqualValues(t, 1, *fresh.ProfileID)
	require.EqualValues(t, 2, *fresh.ActiveID)
	require.Equal(t, []int64{1, 2}, fresh.ProfileIDs)
	require.False(t, state.SetLLMState(LLMState{ChainRevision: 2}))
	require.Equal(t, fresh, state.TaskLLMState(), "stale publications must leave every field unchanged")

	// Failover can change the active profile without changing chain revision.
	fresh.ActiveID = nil
	fresh.FailoverState, fresh.FailoverReason = "chain_exhausted", "quota"
	require.True(t, state.SetLLMState(fresh))
	require.Equal(t, fresh, state.TaskLLMState())
	require.True(t, state.SetLLMState(LLMState{ChainRevision: 4}))
	require.Nil(t, state.TaskLLMState().ProfileID)
	require.Nil(t, state.TaskLLMState().ActiveID)
	require.Equal(t, []int64{}, state.TaskLLMState().ProfileIDs)
}

func TestStateConcurrentUpdatesDoNotLoseLifecycleChanges(t *testing.T) {
	var state taskState
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 500 {
				state.updateLifecycle(func(current *LifecycleSnapshot) {
					current.PinnedAt++
					current.SourceTaskIDs = []int64{current.PinnedAt}
				})
				snapshot := state.SnapshotLifecycle()
				if len(snapshot.SourceTaskIDs) != 1 || snapshot.SourceTaskIDs[0] != snapshot.PinnedAt {
					t.Error("mixed lifecycle snapshot")
					return
				}
				state.SetLLMState(LLMState{ChainRevision: snapshot.PinnedAt, ProfileIDs: snapshot.SourceTaskIDs})
				model := state.TaskLLMState()
				if len(model.ProfileIDs) != 1 || model.ProfileIDs[0] != model.ChainRevision {
					t.Error("mixed model snapshot")
					return
				}
				snapshot.SourceTaskIDs[0], model.ProfileIDs[0] = -1, -1
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 2000, state.SnapshotLifecycle().PinnedAt)
	require.EqualValues(t, 2000, state.TaskLLMState().ChainRevision)
}

func TestStateLifecycleSnapshotCopiesContextSlices(t *testing.T) {
	var owner taskState
	owner.updateLifecycle(func(current *LifecycleSnapshot) {
		*current = LifecycleSnapshot{Status: "running", SourceTaskIDs: []int64{11, 12}, CompanyIDs: []int64{21, 22}}
	})

	snapshot := owner.SnapshotLifecycle()
	snapshot.SourceTaskIDs[0] = 99
	snapshot.CompanyIDs[0] = 98

	fresh := owner.SnapshotLifecycle()
	if got := fresh.SourceTaskIDs[0]; got != 11 {
		t.Fatalf("snapshot source IDs alias task storage: got %d", got)
	}
	if got := fresh.CompanyIDs[0]; got != 21 {
		t.Fatalf("snapshot company IDs alias task storage: got %d", got)
	}

	sources := []int64{31, 32}
	companies := []int64{41, 42}
	owner.updateLifecycle(func(state *LifecycleSnapshot) {
		state.SourceTaskIDs = sources
		state.CompanyIDs = companies
	})
	sources[0] = 97
	companies[0] = 96

	fresh = owner.SnapshotLifecycle()
	if got := fresh.SourceTaskIDs[0]; got != 31 {
		t.Fatalf("lifecycle update retained caller source slice: got %d", got)
	}
	if got := fresh.CompanyIDs[0]; got != 41 {
		t.Fatalf("lifecycle update retained caller company slice: got %d", got)
	}
}

func TestStateLifecycleSnapshotConcurrentConsistency(t *testing.T) {
	var owner taskState
	writeState := func(generation int64, queued bool) {
		owner.updateLifecycle(func(state *LifecycleSnapshot) {
			state.Status = map[bool]string{true: "queued", false: "paused"}[queued]
			state.Queued = queued
			state.Paused = !queued
			state.QueuedAt = generation
			state.QueueMode = map[bool]string{true: "resume", false: "bootstrap"}[queued]
			state.CompletedAt = generation
			state.FirstRunAt = generation
			state.DeadlineAt = generation
			state.SourceTaskIDs = []int64{generation, generation + 1}
			state.CompanyIDs = []int64{generation, generation + 1}
		})
	}
	writeState(1, true)

	var wg sync.WaitGroup
	for writer := 0; writer < 4; writer++ {
		writer := writer
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 1; i <= 1000; i++ {
				generation := int64(writer*1000 + i)
				writeState(generation, generation%2 == 0)
			}
		}()
	}

	errCh := make(chan error, 4)
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				state := owner.SnapshotLifecycle()
				if state.Queued == state.Paused {
					errCh <- fmt.Errorf("queued=%v paused=%v", state.Queued, state.Paused)
					return
				}
				wantStatus := map[bool]string{true: "queued", false: "paused"}[state.Queued]
				wantMode := map[bool]string{true: "resume", false: "bootstrap"}[state.Queued]
				if state.Status != wantStatus || state.QueueMode != wantMode {
					errCh <- fmt.Errorf("inconsistent status/mode: %+v", state)
					return
				}
				generation := state.QueuedAt
				if state.CompletedAt != generation || state.FirstRunAt != generation || state.DeadlineAt != generation ||
					len(state.SourceTaskIDs) != 2 || len(state.CompanyIDs) != 2 ||
					state.SourceTaskIDs[0] != generation || state.CompanyIDs[0] != generation {
					errCh <- fmt.Errorf("mixed lifecycle snapshot: %+v", state)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestTaskQuerySnapshotsOwnValuesWithoutServer(t *testing.T) {
	category, profile, active := int64(3), int64(4), int64(5)
	at := time.Unix(1_700_000_000, 123456789)
	lifecycle := LifecycleSnapshot{CategoryID: &category, SourceTaskIDs: []int64{1}, CompanyIDs: []int64{2},
		QueuedAt: at.UnixNano(), CompletedAt: at.Unix(), FirstRunAt: at.Unix(), DeadlineAt: at.Unix()}
	llm := LLMState{ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{4, 5}, ChainRevision: 6}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70, Description: "description", Goal: "goal", CreatedAt: at.Unix(),
		ParentRef: "1", CoverageEnabled: true, TimeoutSeconds: 300, PlanHeartbeatSeconds: 600}
	handle := NewHandle(info, lifecycle, llm, nil)
	registry := &taskRegistry{}
	registry.write(func(w registryWriter) { w.Put(handle) })
	before := *registry.Get("7")
	require.Equal(t, info, before.Info)
	require.Equal(t, at.UnixNano(), before.Lifecycle.QueuedAt)
	require.Equal(t, at.Unix(), before.Lifecycle.CompletedAt)
	require.Equal(t, at.Unix(), before.Lifecycle.FirstRunAt)
	require.Equal(t, at.Unix(), before.Lifecycle.DeadlineAt)
	for _, snapshot := range []*TaskSnapshot{registry.Get("7"), &registry.List()[0]} {
		snapshot.Info.Description = "edited"
		*snapshot.Lifecycle.CategoryID, *snapshot.LLM.ProfileID, *snapshot.LLM.ActiveID = 99, 99, 99
		snapshot.Lifecycle.SourceTaskIDs[0], snapshot.Lifecycle.CompanyIDs[0], snapshot.LLM.ProfileIDs[0] = 99, 99, 99
		require.Equal(t, before, *registry.Get("7"))
	}
}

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
