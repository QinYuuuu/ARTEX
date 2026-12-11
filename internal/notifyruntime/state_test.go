package notifyruntime

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRegistrationSharesStateAndReleasesOnlyItsOwner(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := Get(cfg)
	require.Error(t, err)
	release, err := Register(cfg)
	require.NoError(t, err)
	t.Cleanup(release)
	first, err := Get(cfg)
	require.NoError(t, err)
	copy := *cfg
	second, err := Get(&copy)
	require.NoError(t, err)
	require.Same(t, first, second)
	_, err = Register(cfg)
	require.Error(t, err)
	now := time.Now()
	require.Equal(t, 1, first.TakeTokens(1, 1, 1, now))
	require.Zero(t, second.TakeTokens(1, 1, 1, now))
	release()
	_, err = Get(cfg)
	require.Error(t, err)
	replacementRelease, err := Register(cfg)
	require.NoError(t, err)
	t.Cleanup(replacementRelease)
	replacement, err := Get(cfg)
	require.NoError(t, err)
	release()
	current, err := Get(cfg)
	require.NoError(t, err)
	require.Same(t, replacement, current)
	require.NotSame(t, first, current)
}

func TestConcurrentConsumersShareTokenBudget(t *testing.T) {
	state := &State{}
	now := time.Now()
	var consumed atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() { consumed.Add(int32(state.TakeTokens(7, 20, 1, now))) })
	}
	wg.Wait()
	require.EqualValues(t, 20, consumed.Load())
	require.Equal(t, 20, state.TakeTokens(8, 20, 20, now))
}
