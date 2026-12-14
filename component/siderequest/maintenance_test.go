package siderequest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/Autumn-27/artex/internal/testutil"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSideTaskDrainRejectsPendingSnapshots(t *testing.T) {
	users := &lifecycle.Group{}
	state := sideruntime.New(t.Context(), users)
	s := &maintenance{runs: state}
	snap := dto.SideQuestionSnapshot{Parent: dto.SideQuestionParent{TaskID: 42}, RunID: 1}
	state.PublishSnapshot(snap)
	require.NoError(t, s.DrainTask(t.Context(), "43"))
	require.EqualError(t, s.DrainTask(t.Context(), "42"), "旁路上下文尚未保存，请重试")
	for _, pending := range state.TakePendingSnapshots() {
		state.CompleteSnapshot(pending, false)
	}
	require.NoError(t, s.DrainTask(t.Context(), "42"))
}

func TestFlushRetriesNewestSnapshotAndDiscardsGoneParent(t *testing.T) {
	for _, failure := range []error{errors.New("storage failure"), db.ErrSideParentGone, nil} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			runs := sideruntime.New(t.Context(), &lifecycle.Group{})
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
			s := &maintenance{runs: runs, store: store}
			s.Flush()
			require.Equal(t, &next, runs.LatestSnapshot(first.Parent))
			s.Flush()
			retry := failure != nil && !errors.Is(failure, db.ErrSideParentGone)
			require.Equal(t, retry, runs.HasPendingSnapshots(42))
			if retry {
				store.EXPECT().SaveSnapshot(mock.Anything, next).Return(nil).Once()
				s.Flush()
			}
			require.False(t, runs.HasPendingSnapshots(42))
		})
	}
}

func TestRecoverIsExplicitAndPropagatesFailure(t *testing.T) {
	store := mockdb.NewMockSideRequestStore(t)
	failure := errors.New("recovery failed")
	store.EXPECT().Interrupt(t.Context()).Return(failure).Once()
	s := &maintenance{store: store}
	require.ErrorIs(t, s.Recover(t.Context()), failure)
	store.EXPECT().Interrupt(t.Context()).Return(nil).Once()
	require.NoError(t, s.Recover(t.Context()))
}

func TestDrainWaitsForAnswerPersistenceAndHonorsCallerCancellation(t *testing.T) {
	for _, abandon := range []bool{false, true} {
		t.Run(fmt.Sprint(abandon), func(t *testing.T) {
			execution, store, e, snap := executionFixture(t)
			users := &lifecycle.Group{}
			runs := sideruntime.New(t.Context(), users)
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
			provider := &testutil.LLMProvider{CompleteFunc: func(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
				close(providerStarted)
				<-ctx.Done()
				return llm.Message{}, "", llm.Usage{}, ctx.Err()
			}}
			parent, finish, ok := runs.Begin()
			require.True(t, ok)
			unlock := runs.LockCommands()
			runs.Start(parent, time.Minute, e.ID, snap.Parent, finish, func(ctx context.Context, cancel context.CancelFunc) {
				execution.Run(ctx, cancel, e, snap.Parent, provider, snap, "question")
			})
			unlock()
			<-providerStarted
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			s := &maintenance{runs: runs, store: store}
			result := make(chan error, 1)
			go func() { result <- s.DrainTask(ctx, "42") }()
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
