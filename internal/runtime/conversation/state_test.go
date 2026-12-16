package conversation

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/stretchr/testify/require"
)

func TestAdmissionAndCancellationShareState(t *testing.T) {
	state := &State{}
	require.True(t, state.idle())
	require.Empty(t, state.Running(nil))
	require.False(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if state.acquire(7) {
				admitted.Add(1)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), admitted.Load())
	require.False(t, state.idle())
	require.False(t, state.Cancel(7, apperrors.AbortChatStoppedByUser), "admission alone does not create a cancel handle")
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	state.setCancel(7, cancel)
	other, cancelOther := context.WithCancelCause(t.Context())
	defer cancelOther(nil)
	state.setCancel(8, cancelOther)
	state.markBusy(8)
	state.markBusy(7) // Background publication must retain any existing cancellation.
	require.True(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
	require.ErrorIs(t, context.Cause(ctx), apperrors.AbortChatStoppedByUser)
	require.NoError(t, other.Err())
	require.False(t, state.acquire(7), "stop keeps admission closed until cleanup finishes")
	snapshot := state.Running([]int64{7, 8, 9})
	require.Equal(t, map[int64]bool{7: true, 8: true, 9: false}, snapshot)
	snapshot[7] = false
	require.True(t, state.Running([]int64{7})[7], "snapshots must not expose mutable state")
	state.finishTurn(7, cancel, apperrors.AbortChatTurnFinished)
	require.False(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
	require.True(t, state.acquire(7))
	state.finishTurn(7, cancel, apperrors.AbortChatTurnFinished)
	state.finishTurn(8, cancelOther, apperrors.AbortChatTurnFinished)
	require.ErrorIs(t, context.Cause(other), apperrors.AbortChatTurnFinished)
	require.True(t, state.idle())
}

func TestCancelInvokesHandleOutsideLock(t *testing.T) {
	state := &State{}
	state.markBusy(7)
	state.setCancel(7, func(error) {
		require.True(t, state.Running([]int64{7})[7])
	})
	require.True(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
}

func TestBindingPreservesStateAndIsolatesOwners(t *testing.T) {
	state := &State{}
	execution := stubExecution{Group: lifecycle.New()}
	appCtx := t.Context()
	cfg := &config.Config{RuntimeID: t.Name()}
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Bind(invalid, appCtx, state, execution)
		require.ErrorContains(t, err, "ID is required")
		_, err = Lookup(invalid)
		require.ErrorContains(t, err, "ID is required")
	}
	_, err := Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = Bind(cfg, nil, state, execution)
	require.ErrorContains(t, err, "context is required")
	_, err = Bind(cfg, appCtx, nil, execution)
	require.ErrorContains(t, err, "state is required")
	_, err = Bind(cfg, appCtx, state, nil)
	require.ErrorContains(t, err, "execution is required")
	state.markBusy(7)
	release, err := Bind(cfg, appCtx, state, execution)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Bind(cfg, appCtx, &State{}, execution)
	require.ErrorContains(t, err, "already registered")
	for range 2 {
		got, err := Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, state, got.(*binding).State)
		require.True(t, got.Running([]int64{7})[7])
		gotExecution := got.(*binding).execution
		require.Equal(t, execution, gotExecution)
		gotCtx, err := LookupContext(cfg)
		require.NoError(t, err)
		require.Same(t, appCtx, gotCtx)
	}
	otherCfg := &config.Config{RuntimeID: t.Name() + "-other"}
	other := &State{}
	releaseOther, err := Bind(otherCfg, appCtx, other, execution)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	require.True(t, other.idle())
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Bind(cfg, appCtx, state, execution)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release() // An old release must not remove a replacement binding, even to the same state.
	got, err := Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, state, got.(*binding).State)
	got, err = Lookup(otherCfg)
	require.NoError(t, err)
	require.Same(t, other, got.(*binding).State)
	require.True(t, state.Running([]int64{7})[7], "binding release must not clear active runs")
}

type stubExecution struct{ lifecycle.Group }

func (stubExecution) Runner(dto.Conversation) (ChatRunner, error) { return nil, nil }
