package tool

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRuntimeIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := Bindings{DefaultsFunc: func(key string) (dto.ToolDefaults, bool) { return dto.ToolDefaults{Key: key}, true }, TestFunc: func(context.Context, dto.ToolTestInput) dto.ToolTestResult { return dto.ToolTestResult{} }}
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	runtime, err := Get(&copy)
	require.NoError(t, err)
	defaults, ok := runtime.Defaults("demo")
	require.True(t, ok)
	require.Equal(t, "demo", defaults.Key)
	_, err = Register(cfg, b)
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	releaseNew, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Register(invalid, b)
		require.Error(t, err)
		_, err = Get(invalid)
		require.Error(t, err)
	}
}
