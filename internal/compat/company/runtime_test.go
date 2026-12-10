package company

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestBindingsLifecycle(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := Bindings{CommitDeletionFunc: func(id int64, commit func() (int64, error)) (int64, error) {
		require.EqualValues(t, 7, id)
		return commit()
	}}
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Register(invalid, b)
		require.Error(t, err)
		_, err = Get(invalid)
		require.Error(t, err)
	}
	_, err := Register(cfg, Bindings{})
	require.Error(t, err)
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	runtime, err := Get(&copy)
	require.NoError(t, err)
	n, err := runtime.CommitDeletion(7, func() (int64, error) { return 3, nil })
	require.NoError(t, err)
	require.EqualValues(t, 3, n)
	_, err = Register(cfg, b)
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	next, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(next)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
}
