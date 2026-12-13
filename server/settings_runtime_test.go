package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/stretchr/testify/require"
)

func TestSettingsBindingSharesSearchStateAndReleasesIt(t *testing.T) {
	m := &Manager{}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	on, backend, key := true, "tavily", "saved"
	m.searchState.Publish(dto.WebSearchUpdate{Enabled: &on, Backend: &backend, TavilyKey: &key})
	s := &Server{m: m, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	state, err := settingsruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, &m.searchState, state)
	gotOn, gotBackend, _, gotKey, _ := m.WebSearch()
	require.True(t, gotOn)
	require.Equal(t, backend, gotBackend)
	require.Equal(t, key, gotKey)
	proxy := "http://search:80"
	state.Publish(dto.WebSearchUpdate{Proxy: &proxy})
	_, _, _, _, gotProxy := m.WebSearch()
	require.Equal(t, proxy, gotProxy)
	again, err := s.httpConfig()
	require.NoError(t, err)
	require.Same(t, cfg, again)
	require.Len(t, m.resourceReleases, 1)
	require.NoError(t, m.Close())
	_, err = settingsruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	require.Equal(t, proxy, state.Snapshot().WebSearchProxy)
}
