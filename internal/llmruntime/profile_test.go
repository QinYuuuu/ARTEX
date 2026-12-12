package llmruntime

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

type availability bool

func (a availability) ProfileAvailable(int64) bool { return bool(a) }

func TestProfileResolverBindingLifecycle(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := LookupProfileResolver(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = BindProfileResolver(nil, availability(true))
	require.Error(t, err)
	_, err = BindProfileResolver(cfg, nil)
	require.Error(t, err)
	release, err := BindProfileResolver(cfg, availability(true))
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = BindProfileResolver(cfg, availability(false))
	require.ErrorContains(t, err, "already registered")
	resolver, err := LookupProfileResolver(&config.Config{RuntimeID: cfg.RuntimeID})
	require.NoError(t, err)
	require.True(t, resolver.ProfileAvailable(7))
	release()
	_, err = LookupProfileResolver(cfg)
	require.ErrorContains(t, err, "not initialized")
}
