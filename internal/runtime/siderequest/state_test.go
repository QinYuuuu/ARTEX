package siderequest

import (
	"context"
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
