package siderequest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSideTaskDrainRejectsPendingSnapshots(t *testing.T) {
	users := lifecycle.New()
	state := New(t.Context(), users, nil, 0)
	snap := dto.SideQuestionSnapshot{Parent: dto.SideQuestionParent{TaskID: 42}, RunID: 1}
	state.PublishSnapshot(snap)
	require.NoError(t, state.DrainTask(t.Context(), "43"))
	require.EqualError(t, state.DrainTask(t.Context(), "42"), "旁路上下文尚未保存，请重试")
	for _, pending := range state.takePendingSnapshots() {
		state.completeSnapshot(pending, false)
	}
	require.NoError(t, state.DrainTask(t.Context(), "42"))
}

func TestFlushRetriesNewestSnapshotAndDiscardsGoneParent(t *testing.T) {
	for _, failure := range []error{errors.New("storage failure"), db.ErrSideParentGone, nil} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			runs := New(t.Context(), lifecycle.New(), nil, 0)
			first := dto.SideQuestionSnapshot{Parent: dto.SideQuestionParent{TaskID: 42}, RunID: 1, Version: 1}
			next := first
			next.Version++
			runs.PublishSnapshot(first)
			store := mockdb.NewMockSideRequestStore(t)
			store.EXPECT().SaveSnapshot(mock.Anything, first).RunAndReturn(func(ctx context.Context, _ dto.SideQuestionSnapshot) error {
				require.NoError(t, ctx.Err())
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.InDelta(t, 3, time.Until(deadline).Seconds(), 0.5)
				runs.PublishSnapshot(next)
				return failure
			}).Once()
			store.EXPECT().SaveSnapshot(mock.Anything, next).Return(failure).Once()
			runs.store = store
			runs.Flush()
			require.Equal(t, &next, runs.LatestSnapshot(first.Parent))
			runs.Flush()
			retry := failure != nil && !errors.Is(failure, db.ErrSideParentGone)
			require.Equal(t, retry, runs.hasPendingSnapshots(42))
			if retry {
				store.EXPECT().SaveSnapshot(mock.Anything, next).Return(nil).Once()
				runs.Flush()
			}
			require.False(t, runs.hasPendingSnapshots(42))
		})
	}
}

func TestRecoverIsExplicitAndPropagatesFailure(t *testing.T) {
	store := mockdb.NewMockSideRequestStore(t)
	failure := errors.New("recovery failed")
	store.EXPECT().Interrupt(t.Context()).Return(failure).Once()
	s := &State{store: store}
	require.ErrorIs(t, s.Recover(t.Context()), failure)
	store.EXPECT().Interrupt(t.Context()).Return(nil).Once()
	require.NoError(t, s.Recover(t.Context()))
}

func TestDrainWaitsForAnswerPersistenceAndHonorsCallerCancellation(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		t.Run(fmt.Sprint(abandon), func(t *testing.T) {
			_, store, e, snap := executionFixture(t)
			users := lifecycle.New()

			providerStarted := make(chan struct{})
			finalWrite := make(chan struct{})
			releaseWrite := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseWrite) }) }
			defer func() { release(); users.Cancel(nil); users.Wait() }()
			store.EXPECT().Memory(mock.Anything, e).Return(dto.SideQuestionMemory{}, nil).Once()
			store.EXPECT().ReplayPage(mock.Anything, admittedRequest(e), int64(0)).Return(nil, nil).Once()
			store.EXPECT().Update(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, row dto.SideRequest) (bool, error) {
				if row.Status != "running" {
					close(finalWrite)
					<-releaseWrite
				}
				return true, nil
			})
			provider := &tests.LLMProvider{CompleteFunc: func(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
				close(providerStarted)
				<-ctx.Done()
				return llm.Message{}, "", llm.Usage{}, ctx.Err()
			}}
			runs := startAnswer(t, users, store, e, snap, provider)
			<-providerStarted
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- runs.DrainTask(ctx, "42") }()
			select {
			case <-finalWrite:
			case <-ctx.Done():
				t.Fatal("archive did not cancel the answer")
			}
			select {
			case err := <-result:
				t.Fatalf("drain returned before final persistence: %v", err)
			default:
			}
			if abandon {
				cancel()
			} else {
				release()
			}
			select {
			case err := <-result:
				if abandon {
					require.ErrorIs(t, err, context.Canceled)
				} else {
					require.NoError(t, err)
				}
			case <-time.After(time.Second):
				t.Fatal("drain did not finish")
			}
		})
	}
}

func TestDrainDeadlineCoversCommandLockAndPersistence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := New(t.Context(), lifecycle.New(), nil, 0)
		store := mockdb.NewMockSideRequestStore(t)
		state.store = store
		snap := dto.SideQuestionSnapshot{Parent: dto.SideQuestionParent{TaskID: 42}, RunID: 1}
		state.PublishSnapshot(snap)

		// A concurrent submission must not extend the task's deadline.
		res, err := state.Reserve()
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		require.ErrorIs(t, state.DrainTask(ctx, "42"), context.DeadlineExceeded)
		res.Abort()

		// Even a checkpoint already handed to the store is bounded by the
		// remaining budget and is retained for the next independent flush.
		ctx, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		deadline, _ := ctx.Deadline()
		store.EXPECT().SaveSnapshot(mock.Anything, snap).RunAndReturn(func(writeCtx context.Context, _ dto.SideQuestionSnapshot) error {
			got, _ := writeCtx.Deadline()
			require.Equal(t, deadline, got)
			<-writeCtx.Done()
			return writeCtx.Err()
		}).Once()
		require.ErrorIs(t, state.DrainTask(ctx, "42"), context.DeadlineExceeded)
		require.Equal(t, &snap, state.LatestSnapshot(snap.Parent))
		store.EXPECT().SaveSnapshot(mock.Anything, snap).Return(nil).Once()
		state.Flush()
		require.Nil(t, state.LatestSnapshot(snap.Parent))
	})
}
