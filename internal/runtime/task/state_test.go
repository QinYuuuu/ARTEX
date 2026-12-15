package task

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStateLifecycleOwnsPointersAndSlices(t *testing.T) {
	var state taskState
	category := int64(7)
	input := LifecycleSnapshot{
		Name: "task", CategoryID: &category, CategoryName: "category",
		SourceTaskIDs: []int64{1, 2}, CompanyIDs: []int64{3, 4},
	}
	state.UpdateLifecycle(func(current *LifecycleSnapshot) { *current = input })
	category = 99
	input.SourceTaskIDs[0], input.CompanyIDs[0] = 99, 99

	snapshot := state.SnapshotLifecycle()
	require.EqualValues(t, 7, *snapshot.CategoryID)
	require.Equal(t, []int64{1, 2}, snapshot.SourceTaskIDs)
	require.Equal(t, []int64{3, 4}, snapshot.CompanyIDs)
	*snapshot.CategoryID = 99
	snapshot.SourceTaskIDs[0], snapshot.CompanyIDs[0] = 99, 99

	var retained *LifecycleSnapshot
	state.UpdateLifecycle(func(current *LifecycleSnapshot) {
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

func TestStateLifecycleTimeUnitsAndMetadata(t *testing.T) {
	var state taskState
	metadata := LifecycleSnapshot{
		Name: "task", PinnedAt: 5, CategoryName: "category",
		SourceTaskIDs: []int64{1}, CompanyIDs: []int64{2},
	}
	state.UpdateLifecycle(func(current *LifecycleSnapshot) { *current = metadata })
	queued := time.Unix(1_700_000_000, 123_456_789)
	state.ApplyLifecycle(Lifecycle{
		Status: "running", Queued: true, QueueMode: "resume", QueuedAt: queued,
		CompletedAt: queued.Add(time.Second), FirstRunAt: queued.Add(2 * time.Second), DeadlineAt: queued.Add(3 * time.Second),
	})
	snapshot := state.SnapshotLifecycle()
	require.Equal(t, queued.UnixNano(), snapshot.QueuedAt)
	require.Equal(t, queued.Unix()+1, snapshot.CompletedAt)
	require.Equal(t, queued.Unix()+2, snapshot.FirstRunAt)
	require.Equal(t, queued.Unix()+3, snapshot.DeadlineAt)
	require.Equal(t, queued, state.Lifecycle().QueuedAt)
	require.Equal(t, time.Unix(queued.Unix()+1, 0), state.Lifecycle().CompletedAt)
	require.Equal(t, time.Unix(queued.Unix()+2, 0), state.Lifecycle().FirstRunAt)
	require.Equal(t, time.Unix(queued.Unix()+3, 0), state.Lifecycle().DeadlineAt)
	state.ApplyLifecycle(Lifecycle{})
	require.Equal(t, Lifecycle{}, state.Lifecycle())
	require.Equal(t, metadata, state.SnapshotLifecycle(), "lifecycle publication must retain metadata and scope")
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
				state.UpdateLifecycle(func(current *LifecycleSnapshot) {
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
	owner.UpdateLifecycle(func(current *LifecycleSnapshot) {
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
	owner.UpdateLifecycle(func(state *LifecycleSnapshot) {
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
		owner.UpdateLifecycle(func(state *LifecycleSnapshot) {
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
