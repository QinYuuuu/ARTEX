package siderequest

import (
	"context"
	"errors"
	"sync"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/require"
)

func TestSnapshotsKeepNewestRunAndVersion(t *testing.T) {
	state := New(t.Context(), lifecycle.New(), nil, 0)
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
	require.True(t, state.hasPendingSnapshots(7))
	require.True(t, state.hasPendingSnapshots(8))
	require.False(t, state.hasPendingSnapshots(9))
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
			state := New(t.Context(), lifecycle.New(), nil, 0)
			state.PublishSnapshot(first)
			require.NoError(t, state.lock(t.Context()))
			defer state.unlock()
			batch := state.takePendingSnapshots()
			require.Equal(t, map[string]dto.SideQuestionSnapshot{parent.Key(): first}, batch)
			require.Equal(t, &first, state.LatestSnapshot(parent), "in-flight persistence must not evict the cache")
			if tc.next != nil {
				state.PublishSnapshot(*tc.next)
			}
			state.completeSnapshot(first, tc.retry)
			want := tc.next
			if want == nil && tc.retry {
				want = &first
			}
			require.Equal(t, want, state.LatestSnapshot(parent))
			require.Equal(t, want != nil, state.hasPendingSnapshots(7))
			pending := state.takePendingSnapshots()
			if want == nil {
				require.Empty(t, pending)
			} else {
				require.Equal(t, map[string]dto.SideQuestionSnapshot{parent.Key(): *want}, pending)
				state.completeSnapshot(*want, false)
			}
			// Successful writes and removed parents both discard the cache, but
			// must retain the watermark against late or repeated publication.
			state.PublishSnapshot(first)
			require.Nil(t, state.LatestSnapshot(parent))
			require.Empty(t, state.takePendingSnapshots())
		})
	}
}

func TestConcurrentSnapshotPublicationAndFlush(t *testing.T) {
	state := New(t.Context(), lifecycle.New(), nil, 0)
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
			require.NoError(t, state.lock(t.Context()))
			for _, snap := range state.takePendingSnapshots() {
				state.completeSnapshot(snap, true)
			}
			state.unlock()
		}
	})
	wg.Wait()
	want := dto.SideQuestionSnapshot{Parent: parent, RunID: 1, Version: 32}
	require.Equal(t, &want, state.LatestSnapshot(parent))
	require.Equal(t, map[string]dto.SideQuestionSnapshot{parent.Key(): want}, state.takePendingSnapshots())
}

func TestCancelWorkerMatchesWholeParent(t *testing.T) {
	state := New(t.Context(), lifecycle.New(), nil, 0)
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
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		state.runs[p.Key()] = run{parent: p, cancel: cancel}
		contexts[i] = ctx
	}
	state.CancelWorker("42", 8, 9)
	require.ErrorIs(t, contexts[0].Err(), context.Canceled)
	for _, ctx := range contexts[1:] {
		require.NoError(t, ctx.Err())
	}
	(*State)(nil).CancelWorker("42", 8, 9)
}

func TestClearAndConversationCancellationOnlyAffectSelectedParent(t *testing.T) {
	state := New(t.Context(), lifecycle.New(), nil, 0)
	store := mockdb.NewMockSideRequestStore(t)
	state.store = store
	parents := []dto.SideQuestionParent{{ConversationID: 7}, {ConversationID: 8}, {TaskID: 7, ExplorationID: 9}}
	contexts := make([]context.Context, len(parents))
	for i, p := range parents {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		contexts[i] = ctx
		state.runs[p.Key()] = run{parent: p, cancel: cancel}
	}
	failure := errors.New("clear failed")
	store.EXPECT().Clear(t.Context(), parents[0].Key()).Run(func(context.Context, string) {
		require.ErrorIs(t, contexts[0].Err(), context.Canceled)
		require.NoError(t, contexts[1].Err())
		require.NoError(t, contexts[2].Err())
	}).Return(failure).Once()
	require.ErrorIs(t, state.Clear(t.Context(), parents[0]), failure)
	state.CancelConversation(8)
	require.ErrorIs(t, contexts[1].Err(), context.Canceled)
	require.NoError(t, contexts[2].Err())
	require.Len(t, state.runs, 3)
}

func TestSnapshotReadKeepsNestedMessagesIndependent(t *testing.T) {
	state := New(t.Context(), lifecycle.New(), nil, 0)
	parent := dto.SideQuestionParent{ConversationID: 1}
	snap := dto.SideQuestionSnapshot{Parent: parent, RunID: 3, Request: llm.CompletionRequest{Messages: []llm.Message{llm.UserText("original")}}}
	state.PublishSnapshot(snap)
	got := state.LatestSnapshot(parent)
	require.NotNil(t, got)
	got.Request.Messages[0].Content[0] = llm.TextBlock("changed")
	require.Equal(t, "original", state.LatestSnapshot(parent).Request.Messages[0].Text())
	require.Equal(t, "original", state.takePendingSnapshots()[parent.Key()].Request.Messages[0].Text())
}
