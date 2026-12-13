package settings

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRuntimeRegistrationAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = Register(cfg, Bindings{})
	require.ErrorContains(t, err, "incomplete")
	calls := 0
	bindings := Bindings{
		TrafficChangedFunc:     func() { calls++ },
		ApplyGlobalProxyFunc:   func(string) error { return nil },
		InvalidateProfilesFunc: func() {}, RebuildFunc: func() error { return nil }, ReconcileConcurrencyFunc: func() {},
	}
	release, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Register(cfg, bindings)
	require.ErrorContains(t, err, "already registered")
	for range 2 {
		runtime, err := Get(cfg)
		require.NoError(t, err)
		runtime.TrafficChanged()
	}
	require.Equal(t, 2, calls)
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
}
