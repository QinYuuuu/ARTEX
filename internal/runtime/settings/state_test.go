package settings

import (
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestPublicationCopiesValuesAndPreservesOmittedFields(t *testing.T) {
	var state State
	on, backend, key, proxy := true, "tavily", "saved", "http://proxy:80"
	state.Publish(dto.WebSearchUpdate{Enabled: &on, Backend: &backend, TavilyKey: &key, Proxy: &proxy})
	want := dto.WebSearchState{WebSearchEnabled: true, WebSearchBackend: "tavily", TavilyKey: "saved", WebSearchProxy: "http://proxy:80"}
	on, backend, key, proxy = false, "changed", "changed", "changed"
	require.Equal(t, want, state.Snapshot())
	snapshot := state.Snapshot()
	snapshot.TavilyKey = "local"
	require.Equal(t, want, state.Snapshot())
	state.Publish(dto.WebSearchUpdate{})
	require.Equal(t, want, state.Snapshot())
	empty := ""
	state.Publish(dto.WebSearchUpdate{TavilyKey: &empty})
	want.TavilyKey = ""
	require.Equal(t, want, state.Snapshot())
}

func TestConcurrentPublicationKeepsSnapshotsConsistent(t *testing.T) {
	var state State
	var wg sync.WaitGroup
	for _, key := range []string{"first", "second"} {
		wg.Go(func() {
			for range 200 {
				state.Publish(dto.WebSearchUpdate{BraveKey: &key, TavilyKey: &key})
				state.PublishTraffic(key == "first")
				state.PublishGlobalProxy(key)
				runtime := state.RuntimeSnapshot()
				if runtime.GlobalProxy != "first" && runtime.GlobalProxy != "second" {
					t.Error("runtime snapshot lost the published proxy")
				}
				snapshot := state.Snapshot()
				if snapshot.BraveKey != snapshot.TavilyKey {
					t.Error("snapshot contains fields from different publications")
				}
			}
		})
	}
	wg.Wait()
}

func TestRuntimeSnapshotCopiesValuesAndClearsFields(t *testing.T) {
	var state State
	state.PublishTraffic(true)
	state.PublishGlobalProxy("http://proxy:80")
	snapshot := state.RuntimeSnapshot()
	require.Equal(t, dto.SettingsState{TrafficCapture: true, GlobalProxy: "http://proxy:80"}, snapshot)
	snapshot.GlobalProxy = "local"
	require.Equal(t, "http://proxy:80", state.RuntimeSnapshot().GlobalProxy)
	state.PublishTraffic(false)
	require.Equal(t, "http://proxy:80", state.RuntimeSnapshot().GlobalProxy)
	state.PublishGlobalProxy("")
	require.Equal(t, dto.SettingsState{}, state.RuntimeSnapshot())
}

func TestBindingIsolationAndRelease(t *testing.T) {
	for _, cfg := range []*config.Config{nil, {}} {
		_, err := Lookup(cfg)
		require.ErrorContains(t, err, "ID is required")
		_, err = Bind(cfg, &State{})
		require.ErrorContains(t, err, "ID is required")
	}
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = Bind(cfg, nil)
	require.ErrorContains(t, err, "state is required")
	state := &State{}
	on := true
	state.Publish(dto.WebSearchUpdate{Enabled: &on})
	state.PublishTraffic(true)
	state.PublishGlobalProxy("http://proxy:80")
	release, err := Bind(cfg, state)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Bind(cfg, &State{})
	require.ErrorContains(t, err, "already registered")
	for range 2 {
		got, err := Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, state, got)
		require.True(t, got.Snapshot().WebSearchEnabled)
	}
	otherCfg := &config.Config{RuntimeID: t.Name() + "/other"}
	other := &State{}
	releaseOther, err := Bind(otherCfg, other)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	require.True(t, state.Snapshot().WebSearchEnabled, "release must not clear borrowed state")
	require.Equal(t, dto.SettingsState{TrafficCapture: true, GlobalProxy: "http://proxy:80"}, state.RuntimeSnapshot())
	got, err := Lookup(otherCfg)
	require.NoError(t, err)
	require.Same(t, other, got)
	require.False(t, got.Snapshot().WebSearchEnabled)
	releaseNew, err := Bind(cfg, state)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	got, err = Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, state, got, "an old release must not remove a new binding")
}
