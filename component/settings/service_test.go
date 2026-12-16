package settings

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type fakeStore struct {
	db.LLMStore
	values       map[string]string
	events       *[]string
	failKey      string
	readError    bool
	profile      *db.LLMProfile
	profileError error
}

func (f *fakeStore) ActiveProfile() (*db.LLMProfile, error) { return f.profile, f.profileError }

func (f *fakeStore) GetSetting(key string) (string, bool, error) {
	if f.readError {
		return "", false, errors.New("read failed")
	}
	v, ok := f.values[key]
	return v, ok, nil
}
func (f *fakeStore) GetBool(key string, def bool) bool {
	v, ok, err := f.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	return v == "true" || v == "1"
}
func (f *fakeStore) SetSetting(key, value string) error {
	*f.events = append(*f.events, "write:"+key)
	if key == f.failKey {
		return errors.New("write failed")
	}
	f.values[key] = value
	return nil
}
func (f *fakeStore) SetBool(key string, value bool) error {
	return f.SetSetting(key, strconv.FormatBool(value))
}

type fixture struct {
	s             *service
	store         *fakeStore
	runtime       dto.SettingsState
	searchUpdates []dto.WebSearchUpdate
	events        []string
	recording     bool
	rebuildErr    error
	proxy         *mockruntime.MockTrafficProxy
}

func newFixture(t *testing.T, snapshots ...dto.WebSearchState) *fixture {
	t.Helper()
	f := &fixture{}
	state := mockruntime.NewMockSettingsState(t)
	for _, snapshot := range snapshots {
		state.EXPECT().Snapshot().Return(snapshot).Once()
	}
	state.EXPECT().Snapshot().Return(dto.WebSearchState{}).Maybe()
	state.EXPECT().RuntimeSnapshot().RunAndReturn(func() dto.SettingsState { return f.runtime }).Maybe()
	state.EXPECT().Publish(mock.Anything).Run(func(in dto.WebSearchUpdate) {
		f.events = append(f.events, "publish:search")
		f.searchUpdates = append(f.searchUpdates, in)
	}).Maybe()
	state.EXPECT().PublishTraffic(mock.Anything).Run(func(on bool) {
		f.events = append(f.events, "publish:traffic")
		f.runtime.TrafficCapture = on
	}).Maybe()
	state.EXPECT().PublishGlobalProxy(mock.Anything).Run(func(proxy string) {
		f.events = append(f.events, "publish:proxy")
		f.runtime.GlobalProxy = proxy
	}).Maybe()
	f.store = &fakeStore{values: map[string]string{}, events: &f.events}
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().InvalidateProfiles().Run(func() { f.events = append(f.events, "invalidate") }).Maybe()
	models.EXPECT().Rebuild().RunAndReturn(func() error {
		f.events = append(f.events, "rebuild")
		return f.rebuildErr
	}).Maybe()
	models.EXPECT().RecordingEnabled().RunAndReturn(func() bool { return f.recording }).Maybe()
	models.EXPECT().SetRecordingEnabled(mock.Anything).Run(func(on bool) {
		f.events = append(f.events, "publish:recording")
		f.recording = on
	}).Maybe()
	scheduler := mockruntime.NewMockTaskScheduler(t)
	scheduler.EXPECT().Reconcile().Run(func() { f.events = append(f.events, "reconcile") }).Maybe()
	f.proxy = mockruntime.NewMockTrafficProxy(t)
	f.s = &service{Reader: Reader{store: f.store, profiles: f.store, state: state}, models: models, scheduler: scheduler, proxy: f.proxy}
	return f
}

func (f *fixture) expectUpstreamProxy(address string, err error) {
	f.proxy.EXPECT().SetUpstreamProxy(address).Run(func(applied string) {
		f.events = append(f.events, "apply:"+applied)
	}).Return(err).Once()
}

func ptr[T any](v T) *T { return &v }

func TestGetDefaultsAndSecrets(t *testing.T) {
	f := newFixture(t, dto.WebSearchState{BraveKey: " secret-brave ", TavilyKey: "\n"})
	f.runtime.GlobalProxy = "http://localhost:8080"
	f.store.values[settingPythonInterp] = " /usr/bin/python3 "
	f.store.values[settingWorkers] = "invalid"
	f.store.values[settingConcurrencyLimit] = "19" // ignored while disabled
	f.store.values[settingNotifyDigestMinutes] = "0"
	out, err := f.s.Get(t.Context())
	require.NoError(t, err)
	require.Equal(t, 3, out.Workers)
	require.Equal(t, 5, out.ConcurrencyLimit)
	require.Equal(t, 30, out.NotifyDigestMins)
	require.Equal(t, "ddgs", out.WebSearchBackend)
	require.Equal(t, "/usr/bin/python3", out.PythonInterpreter)
	require.True(t, out.BraveKeySet)
	require.False(t, out.TavilyKeySet)
	require.True(t, out.NotifyEnabled)
	require.True(t, out.ConstraintsInjectPlanner)
	require.True(t, out.ConstraintsInjectWorker)
	require.False(t, out.AgentTrafficBinding)
	blob, err := json.Marshal(out)
	require.NoError(t, err)
	require.NotContains(t, string(blob), "secret-brave")
	require.NotContains(t, string(blob), "brave_search_api_key")
	// Read failures historically fall back instead of failing GET.
	f.store.readError = true
	_, err = f.s.Get(t.Context())
	require.NoError(t, err)
}

func TestUpdateNormalizesAndKeepsPartialValues(t *testing.T) {
	before := dto.WebSearchState{WebSearchEnabled: true, WebSearchBackend: "tavily", BraveKey: "saved", TavilyKey: "saved2", WebSearchProxy: "http://saved:80"}
	after := before
	after.BraveKey, after.WebSearchProxy = "", ""
	f := newFixture(t, before, after)
	f.store.values[settingConcurrencyOn] = "true"
	f.store.values[settingConcurrencyLimit] = "9"
	out, err := f.s.Update(t.Context(), dto.SettingsPatch{
		NotifyBaseURL: ptr(" https://example.com/// "), NotifyDigestMins: ptr(15),
		PythonInterp: ptr(" /usr/bin/python3 "), Workers: ptr(4),
		ConcurrencyLimit: ptr(0), BraveKey: ptr(""), WebSearchProxy: ptr("  "),
	})
	require.NoError(t, err)
	require.Equal(t, "https://example.com", out.NotifyBaseURL)
	require.Equal(t, 15, out.NotifyDigestMins)
	require.Equal(t, 4, out.Workers)
	require.True(t, out.ConcurrencyEnabled)
	require.Equal(t, 5, out.ConcurrencyLimit)
	require.True(t, out.WebSearchEnabled)
	require.Equal(t, "tavily", out.WebSearchBackend)
	require.False(t, out.BraveKeySet)
	require.True(t, out.TavilyKeySet)
	require.Empty(t, out.WebSearchProxy)
	require.Equal(t, []dto.WebSearchUpdate{
		{Enabled: ptr(true), Backend: ptr("tavily")}, {BraveKey: ptr("")}, {Proxy: ptr("")},
	}, f.searchUpdates)
	require.NotContains(t, f.events, "write:"+settingTavilyKey)
	require.Equal(t, []string{
		"write:" + settingNotifyPublicBaseURL, "write:" + settingNotifyDigestMinutes, "write:" + settingWorkers,
		"write:" + settingConcurrencyLimit, "write:" + settingConcurrencyOn, "reconcile", "write:" + settingPythonInterp,
		"write:" + settingWebSearchOn, "write:" + settingWebSearchBackend, "publish:search",
		"write:" + settingBraveKey, "publish:search", "write:" + settingWebSearchProxy, "publish:search", "rebuild",
	}, f.events)
}

func TestUpdateEffectsFollowPersistence(t *testing.T) {
	f := newFixture(t)
	f.expectUpstreamProxy("http://localhost:8080", nil)
	out, err := f.s.Update(t.Context(), dto.SettingsPatch{
		ConstraintsInjectPlanner: ptr(false), ConstraintsInjectWorker: ptr(false), NoaCompaction: ptr(true), NotifyEnabled: ptr(false),
		LLMRecord: ptr(true), LLMPoolEnabled: ptr(true), LLMPoolBindFallback: ptr(true),
		AgentTrafficBinding: ptr(true), TrafficCapture: ptr(true), GlobalProxy: ptr(" http://localhost:8080 "),
	})
	require.NoError(t, err)
	require.True(t, out.TrafficCapture)
	require.True(t, out.LLMRecord)
	require.Equal(t, "http://localhost:8080", out.GlobalProxy)
	require.Equal(t, []string{
		"write:" + settingConstraintsInjectPlanner, "write:" + settingConstraintsInjectWorker,
		"write:" + settingNoaCompaction, "write:" + settingNotifyEnabled,
		"write:" + settingLLMRecord, "publish:recording", "write:" + settingLLMPoolOn,
		"write:" + settingLLMPoolBindFallback, "invalidate", "write:" + settingAgentTrafficBinding,
		"write:" + settingTrafficCapture, "publish:traffic", "write:" + settingGlobalProxy, "publish:proxy", "apply:http://localhost:8080", "rebuild",
	}, f.events)
}

func TestUpdateValidationAndHistoricalFailureCategories(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in      dto.SettingsPatch
		failKey string
		invalid bool
	}{
		{"url", dto.SettingsPatch{NotifyBaseURL: ptr("ftp://example.com")}, "", true},
		{"digest low", dto.SettingsPatch{NotifyDigestMins: ptr(0)}, "", true},
		{"digest high", dto.SettingsPatch{NotifyDigestMins: ptr(1441)}, "", true},
		{"workers", dto.SettingsPatch{Workers: ptr(0)}, "", true},
		{"proxy", dto.SettingsPatch{GlobalProxy: ptr("ftp://localhost")}, "", true},
		{"workers storage", dto.SettingsPatch{Workers: ptr(2)}, settingWorkers, true},
		{"concurrency storage", dto.SettingsPatch{ConcurrencyEnabled: ptr(true)}, settingConcurrencyOn, true},
		{"proxy storage", dto.SettingsPatch{GlobalProxy: ptr("")}, settingGlobalProxy, true},
		{"recording storage", dto.SettingsPatch{LLMRecord: ptr(true)}, settingLLMRecord, false},
		{"traffic storage", dto.SettingsPatch{TrafficCapture: ptr(true)}, settingTrafficCapture, false},
		{"notify storage", dto.SettingsPatch{NotifyEnabled: ptr(true)}, settingNotifyEnabled, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.failKey = tc.failKey
			_, err := f.s.Update(t.Context(), tc.in)
			require.Error(t, err)
			var app *apperrors.Error
			if tc.invalid {
				require.ErrorAs(t, err, &app)
				require.Equal(t, apperrors.Invalid, app.Kind)
			} else {
				require.False(t, errors.As(err, &app))
			}
			require.NotContains(t, f.events, "rebuild")
			require.NotContains(t, f.events, "reconcile")
			require.NotContains(t, f.events, "publish:recording")
			require.NotContains(t, f.events, "publish:traffic")
			require.NotContains(t, f.events, "publish:proxy")
		})
	}
}

func TestFailurePreservesEarlierWritesAndPublications(t *testing.T) {
	t.Run("late validation", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.s.Update(t.Context(), dto.SettingsPatch{NotifyEnabled: ptr(false), NotifyBaseURL: ptr("ftp://bad")})
		require.Error(t, err)
		require.Equal(t, "false", f.store.values[settingNotifyEnabled])
	})
	t.Run("second pool write", func(t *testing.T) {
		f := newFixture(t)
		f.store.failKey = settingLLMPoolBindFallback
		_, err := f.s.Update(t.Context(), dto.SettingsPatch{LLMPoolEnabled: ptr(true), LLMPoolBindFallback: ptr(true)})
		require.Error(t, err)
		require.Equal(t, "true", f.store.values[settingLLMPoolOn])
		require.NotContains(t, f.events, "invalidate")
	})
	t.Run("web search staged publication", func(t *testing.T) {
		f := newFixture(t)
		f.store.failKey = settingTavilyKey
		_, err := f.s.Update(t.Context(), dto.SettingsPatch{WebSearchEnabled: ptr(true), WebSearchBackend: ptr(" "), BraveKey: ptr(" raw "), TavilyKey: ptr("new"), WebSearchProxy: ptr("http://proxy:80")})
		require.Error(t, err)
		require.Equal(t, []dto.WebSearchUpdate{
			{Enabled: ptr(true), Backend: ptr("ddgs")}, {BraveKey: ptr(" raw ")},
		}, f.searchUpdates)
		require.NotContains(t, f.events, "write:"+settingWebSearchProxy)
		require.NotContains(t, f.events, "rebuild")
	})
	t.Run("rebuild failure", func(t *testing.T) {
		f := newFixture(t)
		f.rebuildErr = errors.New("rebuild failed")
		_, err := f.s.Update(t.Context(), dto.SettingsPatch{TrafficCapture: ptr(true)})
		require.ErrorIs(t, err, f.rebuildErr)
		require.True(t, f.runtime.TrafficCapture)
		require.Equal(t, "true", f.store.values[settingTrafficCapture])
	})
	t.Run("proxy effect failure", func(t *testing.T) {
		f := newFixture(t)
		f.expectUpstreamProxy("http://localhost:80", errors.New("proxy apply failed"))
		_, err := f.s.Update(t.Context(), dto.SettingsPatch{GlobalProxy: ptr("http://localhost:80")})
		require.EqualError(t, err, "proxy apply failed")
		require.Equal(t, "http://localhost:80", f.runtime.GlobalProxy)
		require.NotContains(t, f.events, "rebuild")
	})
}

func TestEmptyUpdateAndUnavailable(t *testing.T) {
	f := newFixture(t)
	_, err := f.s.Update(t.Context(), dto.SettingsPatch{})
	require.NoError(t, err)
	require.Empty(t, f.events)
	f.s.store = nil
	_, err = f.s.Get(t.Context())
	require.EqualError(t, err, "database unavailable")
	_, err = f.s.Update(t.Context(), dto.SettingsPatch{})
	require.EqualError(t, err, "database unavailable")
}

func TestRecordingUsesSharedModelStateAfterPersistence(t *testing.T) {
	f := newFixture(t)
	models := f.s.models
	reader := &service{Reader: f.s.Reader, scheduler: f.s.scheduler, proxy: f.proxy, models: models}
	// The live recorder state, rather than a persisted or Server snapshot, is authoritative.
	f.recording = true
	out, err := reader.Get(t.Context())
	require.NoError(t, err)
	require.True(t, out.LLMRecord)
	for _, on := range []bool{false, true} {
		out, err = f.s.Update(t.Context(), dto.SettingsPatch{LLMRecord: &on})
		require.NoError(t, err)
		require.Equal(t, on, out.LLMRecord)
		require.Equal(t, on, models.RecordingEnabled())
		require.Equal(t, strconv.FormatBool(on), f.store.values[settingLLMRecord])
		out, err = reader.Get(t.Context())
		require.NoError(t, err)
		require.Equal(t, on, out.LLMRecord)
	}
	f.store.failKey = settingLLMRecord
	_, err = f.s.Update(t.Context(), dto.SettingsPatch{LLMRecord: ptr(false)})
	require.EqualError(t, err, "write failed")
	require.True(t, models.RecordingEnabled(), "a failed write must not publish the new flag")
	require.NotContains(t, f.events, "rebuild")

	// A later write failure keeps the already committed recording change.
	f.store.failKey = settingLLMPoolOn
	_, err = f.s.Update(t.Context(), dto.SettingsPatch{LLMRecord: ptr(false), LLMPoolEnabled: ptr(true)})
	require.EqualError(t, err, "write failed")
	require.False(t, models.RecordingEnabled())
	require.Equal(t, "false", f.store.values[settingLLMRecord])
}

func TestNewRequiresPublishedRuntime(t *testing.T) {
	s, err := New(&config.Config{RuntimeID: t.Name()})
	require.ErrorContains(t, err, "settings runtime is not initialized")
	require.Nil(t, s)
}

func TestPublicationPrecedesRuntimeEffects(t *testing.T) {
	f := newFixture(t)
	store := mockdb.NewMockMCPStore(t)
	f.s.mcp = store
	store.EXPECT().List(mock.Anything).RunAndReturn(func(context.Context) ([]*db.MCPServer, error) {
		require.Equal(t, "true", f.store.values[settingTrafficCapture])
		require.True(t, f.runtime.TrafficCapture)
		f.events = append(f.events, "sync")
		return nil, nil
	}).Once()
	f.expectUpstreamProxy("http://proxy:80", errors.New("transport failed"))
	_, err := f.s.Update(t.Context(), dto.SettingsPatch{TrafficCapture: ptr(true), GlobalProxy: ptr(" http://proxy:80 ")})
	require.EqualError(t, err, "transport failed")
	require.Equal(t, []string{"write:" + settingTrafficCapture, "publish:traffic", "sync", "write:" + settingGlobalProxy, "publish:proxy", "apply:http://proxy:80"}, f.events)
	require.Equal(t, "http://proxy:80", f.store.values[settingGlobalProxy])
	require.Equal(t, "http://proxy:80", f.runtime.GlobalProxy)
	f.store.failKey = settingTrafficCapture
	_, err = f.s.Update(t.Context(), dto.SettingsPatch{TrafficCapture: ptr(false)})
	require.EqualError(t, err, "write failed")
	require.True(t, f.runtime.TrafficCapture)
}

func TestFindingTrafficBindingReadsCurrentSetting(t *testing.T) {
	t.Parallel()
	reader := &Reader{}
	require.False(t, reader.FindingTrafficBindingEnabled())
	store := mockdb.NewMockSettingsStore(t)
	reader.store = store
	for _, on := range []bool{true, false} {
		store.EXPECT().GetBool(settingAgentTrafficBinding, false).Return(on).Once()
		require.Equal(t, on, reader.FindingTrafficBindingEnabled())
	}
}
