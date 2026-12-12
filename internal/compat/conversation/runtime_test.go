package conversation

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func bindings() Bindings {
	return Bindings{
		RunningFunc:    func([]int64) map[int64]bool { return nil },
		CheckModelFunc: func(dto.Conversation) error { return nil },
		AcquireFunc:    func(int64) bool { return true }, CancelFunc: func(int64) bool { return false }, CancelSideFunc: func(int64) {},
		StartFunc: func(dto.Conversation, string, []dto.ChatAttachment, string) {},
	}
}
func TestRuntimeRegistrationAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := bindings()
	_, _, err := Get(cfg)
	require.Error(t, err)
	_, err = Register(cfg, nil, b)
	require.EqualError(t, err, "conversation lifecycle context is required")
	_, err = Register(cfg, t.Context(), Bindings{})
	require.Error(t, err)
	release, err := Register(cfg, t.Context(), b)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Register(cfg, t.Context(), b)
	require.Error(t, err)
	for range 2 {
		rt, ctx, err := Get(cfg)
		require.NoError(t, err)
		require.True(t, rt.Acquire(1))
		require.Same(t, t.Context(), ctx)
	}
	other := &config.Config{RuntimeID: t.Name() + "-other"}
	b.AcquireFunc = func(int64) bool { return false }
	otherCtx, cancelOther := context.WithCancel(t.Context())
	defer cancelOther()
	releaseOther, err := Register(other, otherCtx, b)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	rt, ctx, err := Get(other)
	require.NoError(t, err)
	require.False(t, rt.Acquire(1))
	require.Same(t, otherCtx, ctx)
	cancelOther()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	_, originalCtx, err := Get(cfg)
	require.NoError(t, err)
	require.NoError(t, originalCtx.Err(), "application cancellation must remain isolated")
	release()
	_, _, err = Get(cfg)
	require.Error(t, err)
	releaseNew, err := Register(cfg, t.Context(), bindings())
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, _, err = Get(cfg)
	require.NoError(t, err, "stale release must not delete the replacement")
	_, ctx, err = Get(other)
	require.NoError(t, err, "releasing one owner must not release another")
	require.Same(t, otherCtx, ctx)
}
