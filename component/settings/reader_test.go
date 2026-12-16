package settings

import (
	"errors"
	"testing"

	mock_db "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestSettingsWorkersDefaultsAndLiveReads(t *testing.T) {
	store := &fakeStore{values: map[string]string{}}
	r := &Reader{store: store}
	require.Equal(t, 3, r.Workers())
	store.values[settingWorkers] = "11"
	require.Equal(t, 11, r.Workers(), "later calls must observe persisted changes")
	store.readError = true
	require.Equal(t, 3, r.Workers())
}

func TestSettingsConcurrencyReadOrderAndFailures(t *testing.T) {
	store := mock_db.NewMockSettingsStore(t)
	store.EXPECT().GetSetting(settingConcurrencyOn).Return("", false, errors.New("read failed")).Once()
	r := &Reader{store: store}
	on, limit := r.ConcurrencyLimit()
	require.False(t, on)
	require.Zero(t, limit)
	// Disabled/error must not read the limit. An unreadable limit falls back.
	store.EXPECT().GetSetting(settingConcurrencyOn).Return("true", true, nil).Once()
	store.EXPECT().GetSetting(settingConcurrencyLimit).Return("", false, errors.New("read failed")).Once()
	on, limit = r.ConcurrencyLimit()
	require.True(t, on)
	require.Equal(t, 5, limit)
	store.EXPECT().GetSetting(settingConcurrencyOn).Return("true", true, nil).Once()
	store.EXPECT().GetSetting(settingConcurrencyLimit).Return("9", true, nil).Once()
	on, limit = r.ConcurrencyLimit()
	require.True(t, on)
	require.Equal(t, 9, limit)
}

func TestSettingsNoaReadsAtInvocation(t *testing.T) {
	store := &fakeStore{values: map[string]string{}}
	r := &Reader{store: store}
	resolve := r.NoaCompactionEnabled
	require.False(t, resolve())
	for _, value := range []string{"true", "1"} {
		store.values[settingNoaCompaction] = value
		require.True(t, resolve())
	}
	store.values[settingNoaCompaction] = " true "
	require.False(t, resolve(), "GetBool must retain its exact matching semantics")
	store.values[settingNoaCompaction], store.readError = "true", true
	require.False(t, resolve())
}

func TestSettingsSearchOptionsUsePublishedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name, backend, key   string
		enabled, wantEnabled bool
	}{
		{name: "default", enabled: true, wantEnabled: true},
		{name: "brave missing key", backend: "brave-free", enabled: true},
		{name: "brave blank key", backend: "brave-free", key: " \n", enabled: true},
		{name: "brave key", backend: "brave-free", key: " saved ", enabled: true, wantEnabled: true},
		{name: "tavily missing key", backend: "tavily", enabled: true},
		{name: "tavily key", backend: "tavily", key: " saved ", enabled: true, wantEnabled: true},
		{name: "disabled stays disabled", backend: "tavily", key: "saved"},
		{name: "unknown backend preserved", backend: "custom", enabled: true, wantEnabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No store reads are allowed for these backends: persisted values may
			// differ from the last successfully published runtime snapshot.
			r := &Reader{store: mock_db.NewMockSettingsStore(t)}
			state := dto.WebSearchState{WebSearchEnabled: tc.enabled, WebSearchBackend: tc.backend,
				BraveKey: tc.key, TavilyKey: tc.key, WebSearchProxy: " http://proxy:80 "}
			before := state
			out := r.WebSearchOptions(state)
			backend := tc.backend
			if backend == "" {
				backend = "ddgs"
			}
			require.Equal(t, dto.WebSearchOptions{Enabled: tc.wantEnabled, Backend: backend,
				BraveKey: tc.key, TavilyKey: tc.key, Proxy: state.WebSearchProxy}, out)
			require.Equal(t, before, state)
		})
	}
}

func TestSettingsDeepSeekUsesCurrentProfileEvenWhenDisabled(t *testing.T) {
	store := &fakeStore{}
	r := &Reader{store: store, profiles: store}
	state := dto.WebSearchState{WebSearchBackend: "deepseek"}
	want := dto.WebSearchOptions{Backend: "deepseek"}
	require.Equal(t, want, r.WebSearchOptions(state))
	// Preserve the old behavior: protocol/endpoint compatibility is not checked
	// here, and credentials are refreshed without changing the search switch.
	store.profile = &db.LLMProfile{BaseURL: "https://model.invalid", APIKey: "secret", Model: "model-a"}
	want.DeepSeekBaseURL, want.DeepSeekAPIKey, want.DeepSeekModel = store.profile.BaseURL, store.profile.APIKey, store.profile.Model
	require.Equal(t, want, r.WebSearchOptions(state))
	store.profile.Model = "model-b"
	require.Equal(t, "model-b", r.WebSearchOptions(state).DeepSeekModel)
	store.profileError = errors.New("read failed")
	require.Equal(t, dto.WebSearchOptions{Backend: "deepseek"}, r.WebSearchOptions(state))
}

func TestReaderDefaultsBeforePublication(t *testing.T) {
	var reader Reader
	require.Equal(t, dto.WebSearchOptions{Backend: "ddgs"}, reader.CurrentWebSearch())
	require.False(t, reader.NoaCompactionEnabled())
	require.True(t, reader.InjectPlannerConstraints())
	require.True(t, reader.InjectWorkerConstraints())
}

func TestSettingsConstructionDoesNotInitializeDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	service, err := New(nil)
	require.ErrorContains(t, err, "settings runtime ID is required")
	require.Nil(t, service)
	var r Reader
	require.Equal(t, 3, r.Workers())
	on, limit := r.ConcurrencyLimit()
	require.False(t, on)
	require.Zero(t, limit)
	require.False(t, r.NoaCompactionEnabled())
	require.Equal(t, dto.WebSearchOptions{Backend: "deepseek"}, r.WebSearchOptions(dto.WebSearchState{WebSearchBackend: "deepseek"}))
	require.Nil(t, db.GetDB())
}

func TestAgentConstraintsReadAtInvocation(t *testing.T) {
	store := &fakeStore{values: map[string]string{}}
	r := &Reader{store: store}
	planner, worker := r.InjectPlannerConstraints, r.InjectWorkerConstraints
	require.True(t, planner())
	require.True(t, worker())
	store.values[settingConstraintsInjectPlanner] = "false"
	require.False(t, planner())
	require.True(t, worker())
	store.values[settingConstraintsInjectWorker] = "0"
	require.False(t, worker())
	store.readError = true
	require.True(t, planner())
	require.True(t, worker())
}
