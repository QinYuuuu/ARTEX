package agents

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRuntimeBindingIdentityAndCleanup(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	var calls atomic.Int32
	bindings := Bindings{InvalidateProfilesFunc: func() {}, RefreshAgentsFunc: func() { calls.Add(1) }}
	_, err := Register(cfg, Bindings{})
	require.Error(t, err)
	release, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Register(cfg, bindings)
	require.Error(t, err)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { runtime, err := Get(cfg); require.NoError(t, err); runtime.RefreshAgents() })
	}
	wg.Wait()
	require.EqualValues(t, 10, calls.Load())
	release()
	_, err = Get(cfg)
	require.Error(t, err)
	replacement, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(replacement)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
	other := &config.Config{RuntimeID: t.Name() + "/other"}
	_, err = Get(other)
	require.Error(t, err)
}
