package task

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

type drainChat struct {
	cancel func(string, error)
	busy   func(string) bool
}

func (c drainChat) Cancel(id string, cause error) bool {
	if c.cancel == nil {
		return false
	}
	c.cancel(id, cause)
	return true
}
func (c drainChat) Busy(id string) bool { return c.busy(id) }

func TestDrainWaitsForChatAndOperationsWithinSharedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		runs := newRuns()
		require.True(t, runs.BeginTaskOperation("7"))
		var busy atomic.Bool
		busy.Store(true)
		var cancelled error
		var deadline time.Time
		d := drain{
			Runs: runs,
			Chat: drainChat{
				cancel: func(id string, cause error) { cancelled = cause },
				busy:   func(string) bool { return busy.Load() },
			},
			SideQuestions: func(ctx context.Context, id string) error { deadline, _ = ctx.Deadline(); return nil },
		}
		done := make(chan error, 1)
		go func() { done <- d.Wait(t.Context(), "7", "busy") }()
		synctest.Wait()
		require.ErrorIs(t, cancelled, apperrors.AbortTaskDeleted)
		require.Empty(t, done)
		runs.EndTaskOperation("7")
		time.Sleep(time.Second)
		synctest.Wait()
		require.Empty(t, done)
		busy.Store(false)
		time.Sleep(20 * time.Millisecond)
		synctest.Wait()
		require.NoError(t, <-done)
		require.Equal(t, start.Add(10*time.Second), deadline)
	})
}

func TestDrainWaitHonorsContextWhileOperationsRemain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runs := newRuns()
		require.True(t, runs.BeginTaskOperation("9"))
		defer runs.EndTaskOperation("9")
		d := drain{Runs: runs, Chat: drainChat{busy: func(string) bool { return false }}}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		require.EqualError(t, d.Wait(ctx, "9", "busy"), "busy")
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	})
}
