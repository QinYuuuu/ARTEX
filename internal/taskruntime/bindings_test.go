package taskruntime

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestBindingsLifecycle(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	registry := &Registry{}
	registry.Write(func(tasks Writer) {
		tasks.Put(fixtureHandle("1"))
		tasks.SetActive("1")
	})
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Bind(invalid, registry)
		require.Error(t, err)
		_, err = Lookup(invalid)
		require.Error(t, err)
	}
	_, err := Bind(cfg, nil)
	require.Error(t, err)
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := Bind(cfg, registry)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	for range 2 {
		resolved, err := Lookup(&copy)
		require.NoError(t, err)
		require.Same(t, registry, resolved)
		resolved.Read(func(tasks View) { require.Equal(t, fixtureHandle("1"), tasks.Active()) })
	}
	_, err = Bind(cfg, &Registry{})
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	next, err := Bind(cfg, registry)
	require.NoError(t, err)
	t.Cleanup(next)
	release()
	resolved, err := Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, registry, resolved)
	resolved.Read(func(tasks View) { require.Equal(t, fixtureHandle("1"), tasks.Active()) })
}

func TestBindingsShareOnlyThePublishedRegistry(t *testing.T) {
	first, second := &Registry{}, &Registry{}
	for _, tc := range []struct {
		id       string
		registry *Registry
	}{{"first", first}, {"alias", first}, {"second", second}} {
		cfg := &config.Config{RuntimeID: t.Name() + tc.id}
		release, err := Bind(cfg, tc.registry)
		require.NoError(t, err)
		t.Cleanup(release)
		resolved, err := Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, tc.registry, resolved)
	}
	first.Write(func(tasks Writer) { tasks.Put(fixtureHandle("1")) })
	second.Read(func(tasks View) { require.Empty(t, tasks.List()) })
}
