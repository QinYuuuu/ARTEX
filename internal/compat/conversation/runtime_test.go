package conversation

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func bindings() Bindings {
	return Bindings{
		RunningFunc:        func([]int64) map[int64]bool { return nil },
		ProfileReadyFunc:   func(int64) bool { return true },
		PrepareMessageFunc: func(_ dto.Conversation, msg string) (string, error) { return msg, nil },
		AcquireFunc:        func(int64) bool { return true }, CancelFunc: func(int64) bool { return false }, CancelSideFunc: func(int64) {},
		StartFunc: func(dto.Conversation, string, []dto.ChatAttachment, string) {},
	}
}
func TestRuntimeRegistrationAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := bindings()
	_, err := Get(cfg)
	require.Error(t, err)
	_, err = Register(cfg, Bindings{})
	require.Error(t, err)
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Register(cfg, b)
	require.Error(t, err)
	for range 2 {
		rt, err := Get(cfg)
		require.NoError(t, err)
		require.True(t, rt.Acquire(1))
	}
	other := &config.Config{RuntimeID: t.Name() + "-other"}
	b.AcquireFunc = func(int64) bool { return false }
	releaseOther, err := Register(other, b)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	rt, err := Get(other)
	require.NoError(t, err)
	require.False(t, rt.Acquire(1))
	release()
	_, err = Get(cfg)
	require.Error(t, err)
	releaseNew, err := Register(cfg, bindings())
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Get(cfg)
	require.NoError(t, err, "stale release must not delete the replacement")
}
