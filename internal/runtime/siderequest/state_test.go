package siderequest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/stretchr/testify/require"
)

func TestCancellationWaitsForExecutionCleanup(t *testing.T) {
	users := &lifecycle.Group{}
	state := New(t.Context(), users)
	parent, finish, ok := state.Begin()
	require.True(t, ok)
	cancelled := make(chan struct{})
	persisted := make(chan struct{})
	unlock := state.LockCommands()
	state.Start(parent, time.Minute, "request", dto.SideQuestionParent{TaskID: 42}, finish, func(ctx context.Context, _ context.CancelFunc) {
		<-ctx.Done()
		close(cancelled)
		<-persisted
	})
	unlock()
	done := state.CancelWhere(func(p dto.SideQuestionParent) bool { return p.TaskID == 42 })[0]
	users.Cancel(nil)
	<-cancelled
	count, busy := state.Occupancy(dto.SideQuestionParent{TaskID: 42}.Key())
	require.Equal(t, 1, count)
	require.True(t, busy)
	select {
	case <-done:
		t.Fatal("completion published before final writes")
	default:
	}
	waited := make(chan struct{})
	go func() { users.Wait(); close(waited) }()
	select {
	case <-waited:
		t.Fatal("shutdown skipped execution cleanup")
	default:
	}
	close(persisted)
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish")
	}
	<-done
	count, busy = state.Occupancy(dto.SideQuestionParent{TaskID: 42}.Key())
	require.Zero(t, count)
	require.False(t, busy)
	_, _, ok = state.Begin()
	require.False(t, ok)
}

func TestRuntimePreservesLifecycleContextAndTimeout(t *testing.T) {
	type contextKey struct{}
	owner, cancel := context.WithCancel(context.WithValue(t.Context(), contextKey{}, "publisher"))
	defer cancel()
	users := &lifecycle.Group{}
	state := New(owner, users)
	parent, finish, ok := state.Begin()
	require.True(t, ok)
	require.Equal(t, "publisher", parent.Value(contextKey{}))
	observed := make(chan error, 1)
	unlock := state.LockCommands()
	state.Start(parent, time.Millisecond, "request", dto.SideQuestionParent{}, finish, func(ctx context.Context, _ context.CancelFunc) {
		<-ctx.Done()
		observed <- ctx.Err()
	})
	unlock()
	users.Wait()
	require.ErrorIs(t, <-observed, context.DeadlineExceeded)
	require.NoError(t, owner.Err())
}

func TestSnapshotsKeepNewestRunAndVersion(t *testing.T) {
	state := &State{}
	parent := dto.SideQuestionParent{TaskID: 7, ExplorationID: 70}
	require.Nil(t, state.LatestSnapshot(parent))
	want := dto.SideQuestionSnapshot{Parent: parent, RunID: 2, Version: 3, Model: dto.SideQuestionModel{Name: "latest"}}
	state.PublishSnapshot(want)
	for _, old := range []dto.SideQuestionSnapshot{
		{Parent: parent, RunID: 1, Version: 99},
		{Parent: parent, RunID: 2, Version: 2},
		{Parent: parent, RunID: 2, Version: 3, Model: dto.SideQuestionModel{Name: "duplicate"}},
	} {
		state.PublishSnapshot(old)
		require.Equal(t, &want, state.LatestSnapshot(parent))
	}
	want.RunID, want.Version = 3, 1
	state.PublishSnapshot(want)
	require.Equal(t, &want, state.LatestSnapshot(parent))
	copy := state.LatestSnapshot(parent)
	copy.RunID = -1
	require.Equal(t, &want, state.LatestSnapshot(parent), "reading returns a snapshot value copy")
	for _, other := range []dto.SideQuestionParent{
		{TaskID: 7, ExplorationID: 71},
		{TaskID: 7, ExplorationID: 70, IntentID: 9},
		{TaskID: 8, ExplorationID: 70},
		{ConversationID: 7},
	} {
		require.Nil(t, state.LatestSnapshot(other))
		state.PublishSnapshot(dto.SideQuestionSnapshot{Parent: other, RunID: 1})
		require.Equal(t, &want, state.LatestSnapshot(parent))
	}
	require.True(t, state.HasPendingSnapshots(7))
	require.True(t, state.HasPendingSnapshots(8))
	require.False(t, state.HasPendingSnapshots(9))
}

func TestSnapshotCompletionPreservesNewPublicationsAndRetries(t *testing.T) {
	parent := dto.SideQuestionParent{TaskID: 7, ExplorationID: 70}
	first := dto.SideQuestionSnapshot{Parent: parent, RunID: 2, Version: 3}
	for _, tc := range []struct {
		name  string
		next  *dto.SideQuestionSnapshot
		retry bool
	}{
		{name: "persisted"},
		{name: "failed write", retry: true},
		{name: "new version during success", next: &dto.SideQuestionSnapshot{Parent: parent, RunID: 2, Version: 4}},
		{name: "new version during failure", next: &dto.SideQuestionSnapshot{Parent: parent, RunID: 2, Version: 4}, retry: true},
		{name: "new run during success", next: &dto.SideQuestionSnapshot{Parent: parent, RunID: 3, Version: 1}},
		{name: "new run during failure", next: &dto.SideQuestionSnapshot{Parent: parent, RunID: 3, Version: 1}, retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &State{}
			state.PublishSnapshot(first)
			unlock := state.LockCommands()
			defer unlock()
			batch := state.TakePendingSnapshots()
			require.Equal(t, map[string]dto.SideQuestionSnapshot{parent.Key(): first}, batch)
			require.Equal(t, &first, state.LatestSnapshot(parent), "in-flight persistence must not evict the cache")
			if tc.next != nil {
				state.PublishSnapshot(*tc.next)
			}
			state.CompleteSnapshot(first, tc.retry)
			want := tc.next
			if want == nil && tc.retry {
				want = &first
			}
			require.Equal(t, want, state.LatestSnapshot(parent))
			require.Equal(t, want != nil, state.HasPendingSnapshots(7))
			pending := state.TakePendingSnapshots()
			if want == nil {
				require.Empty(t, pending)
			} else {
				require.Equal(t, map[string]dto.SideQuestionSnapshot{parent.Key(): *want}, pending)
				state.CompleteSnapshot(*want, false)
			}
			// Successful writes and removed parents both discard the cache, but
			// must retain the watermark against late or repeated publication.
			state.PublishSnapshot(first)
			require.Nil(t, state.LatestSnapshot(parent))
			require.Empty(t, state.TakePendingSnapshots())
		})
	}
}

func TestConcurrentSnapshotPublicationAndFlush(t *testing.T) {
	state := &State{}
	parent := dto.SideQuestionParent{ConversationID: 7}
	var wg sync.WaitGroup
	for version := int64(1); version <= 32; version++ {
		wg.Go(func() {
			state.PublishSnapshot(dto.SideQuestionSnapshot{Parent: parent, RunID: 1, Version: version})
			_ = state.LatestSnapshot(parent)
		})
	}
	wg.Go(func() {
		for range 32 {
			unlock := state.LockCommands()
			for _, snap := range state.TakePendingSnapshots() {
				state.CompleteSnapshot(snap, true)
			}
			unlock()
		}
	})
	wg.Wait()
	want := dto.SideQuestionSnapshot{Parent: parent, RunID: 1, Version: 32}
	require.Equal(t, &want, state.LatestSnapshot(parent))
	require.Equal(t, map[string]dto.SideQuestionSnapshot{parent.Key(): want}, state.TakePendingSnapshots())
}

func TestCancelWorkerMatchesWholeParent(t *testing.T) {
	users := &lifecycle.Group{}
	state := New(t.Context(), users)
	defer func() { users.Cancel(nil); users.Wait() }()
	parents := []dto.SideQuestionParent{
		{TaskID: 42, ExplorationID: 8, IntentID: 9},
		{TaskID: 42, ExplorationID: 8},
		{TaskID: 42, ExplorationID: 8, IntentID: 10},
		{TaskID: 42, ExplorationID: 7, IntentID: 9},
		{TaskID: 43, ExplorationID: 8, IntentID: 9},
		{ConversationID: 42},
	}
	contexts := make([]context.Context, len(parents))
	for i, p := range parents {
		parent, finish, ok := state.Begin()
		require.True(t, ok)
		started := make(chan context.Context, 1)
		unlock := state.LockCommands()
		state.Start(parent, time.Minute, p.Key(), p, finish, func(ctx context.Context, _ context.CancelFunc) { started <- ctx; <-ctx.Done() })
		unlock()
		contexts[i] = <-started
	}
	state.CancelWorker("42", 8, 9)
	require.ErrorIs(t, contexts[0].Err(), context.Canceled)
	for _, ctx := range contexts[1:] {
		require.NoError(t, ctx.Err())
	}
	(*State)(nil).CancelWorker("42", 8, 9)
}
