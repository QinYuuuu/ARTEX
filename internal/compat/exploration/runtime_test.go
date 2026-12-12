package exploration

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestRuntimeIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	deleting := "one"
	bindings := Bindings{
		IsDeletingFunc: func(id string) bool { return id == deleting },
		SubscribeFunc:  func(string) (<-chan db.Activity, func()) { return nil, func() {} },
	}
	_, err := Register(nil, bindings)
	require.Error(t, err)
	_, err = Register(cfg, Bindings{})
	require.Error(t, err)
	release, err := Register(cfg, bindings)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	first, err := Get(&copy)
	require.NoError(t, err)
	_, err = Register(cfg, bindings)
	require.ErrorContains(t, err, "already registered")
	require.True(t, first.IsDeleting("one"))
	deleting = "two"
	second, err := Get(cfg)
	require.NoError(t, err)
	require.False(t, first.IsDeleting("one"))
	require.True(t, second.IsDeleting("two"))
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
