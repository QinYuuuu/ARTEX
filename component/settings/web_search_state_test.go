package settings

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/settings"
	"github.com/Autumn-27/artex/internal/llmruntime"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/stretchr/testify/require"
)

func TestSearchPublicationPreservesPartialWriteBoundaries(t *testing.T) {
	old := dto.WebSearchState{WebSearchBackend: "tavily", BraveKey: "old-brave", TavilyKey: "old-tavily", WebSearchProxy: "old-proxy"}
	for i, failKey := range []string{settingWebSearchOn, settingWebSearchBackend, settingBraveKey, settingTavilyKey, settingWebSearchProxy} {
		t.Run(failKey, func(t *testing.T) {
			f := newFixture()
			state := &settingsruntime.State{}
			state.Publish(dto.WebSearchUpdate{Backend: &old.WebSearchBackend, BraveKey: &old.BraveKey, TavilyKey: &old.TavilyKey, Proxy: &old.WebSearchProxy})
			f.s.searchState = state
			f.store.failKey = failKey
			_, err := f.s.Update(t.Context(), dto.SettingsPatch{
				WebSearchEnabled: ptr(true), WebSearchBackend: ptr("ddgs"),
				BraveKey: ptr("new-brave"), TavilyKey: ptr("new-tavily"), WebSearchProxy: ptr("new-proxy"),
			})
			require.EqualError(t, err, "write failed")
			want := old
			// Enabled/backend publish together only after both writes succeed.
			if i >= 2 {
				want.WebSearchEnabled, want.WebSearchBackend = true, "ddgs"
			}
			if i >= 3 {
				want.BraveKey = "new-brave"
			}
			if i >= 4 {
				want.TavilyKey = "new-tavily"
			}
			require.Equal(t, want, state.Snapshot())
			if i > 0 {
				require.Equal(t, "true", f.store.values[settingWebSearchOn], "earlier writes are not rolled back")
			}
			require.NotContains(t, f.events, "rebuild")
		})
	}
}

func TestConstructorsBorrowPublishedSearchState(t *testing.T) {
	require.Nil(t, db.GetDB())
	f := newFixture()
	cfg := &config.Config{RuntimeID: t.Name()}
	releaseRuntime, err := legacy.Register(cfg, f.s.runtime.(legacy.Bindings))
	require.NoError(t, err)
	t.Cleanup(releaseRuntime)
	models := &llmruntime.Runtime{}
	models.Initialize()
	t.Cleanup(models.Close)
	releaseModels, err := llmruntime.Bind(cfg, models)
	require.NoError(t, err)
	t.Cleanup(releaseModels)
	_, err = New(cfg)
	require.ErrorContains(t, err, "settings state is not initialized")
	state := &settingsruntime.State{}
	state.Publish(dto.WebSearchUpdate{Backend: ptr("tavily"), TavilyKey: ptr("saved")})
	releaseSearch, err := settingsruntime.Bind(cfg, state)
	require.NoError(t, err)
	t.Cleanup(releaseSearch)
	first, err := New(cfg)
	require.NoError(t, err)
	require.Same(t, state, first.(*service).searchState)
	first.(*service).store = f.store
	_, err = first.Update(t.Context(), dto.SettingsPatch{WebSearchEnabled: ptr(true)})
	require.NoError(t, err)
	second, err := New(cfg)
	require.NoError(t, err)
	require.Same(t, state, second.(*service).searchState)
	second.(*service).store = f.store
	out, err := second.Get(t.Context())
	require.NoError(t, err)
	require.True(t, out.WebSearchEnabled)
	require.Equal(t, "tavily", out.WebSearchBackend)
	require.True(t, out.TavilyKeySet)
	require.Nil(t, db.GetDB(), "constructing settings must not initialize a database")
	releaseSearch()
	_, err = New(cfg)
	require.ErrorContains(t, err, "settings state is not initialized")
	out, err = first.Get(t.Context())
	require.NoError(t, err)
	require.True(t, out.WebSearchEnabled, "releasing the binding must not reset borrowed state")
}
