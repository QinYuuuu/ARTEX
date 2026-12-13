package settings

import (
	"strconv"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/settings"
	"github.com/Autumn-27/artex/internal/llmruntime"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/stretchr/testify/require"
)

func TestSettingsPostgresRoundTrip(t *testing.T) {
	pg := tests.InitSharedTestDB(t)
	store := pg.Settings()
	profile, err := store.ActiveProfile()
	require.NoError(t, err)
	require.Nil(t, profile)
	profileID, err := pg.SaveProfile(&db.LLMProfile{Name: "search test", Format: "anthropic", BaseURL: "http://local.test", APIKey: "test-key", Model: "test-model"})
	require.NoError(t, err)
	require.NoError(t, pg.SetActiveProfile(profileID))
	profile, err = store.ActiveProfile()
	require.NoError(t, err)
	require.Equal(t, profileID, profile.ID)
	require.Equal(t, "http://local.test", profile.BaseURL)
	require.Equal(t, "test-key", profile.APIKey)
	require.Equal(t, "test-model", profile.Model)
	v, ok, err := store.GetSetting("missing-settings-test")
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, v)
	require.True(t, store.GetBool("missing-settings-test", true))
	for _, value := range []string{"true", "1", "false", "TRUE", "garbage", ""} {
		require.NoError(t, store.SetSetting("settings-bool-test", value))
		require.Equal(t, value == "true" || value == "1", store.GetBool("settings-bool-test", true))
	}
	// Both the compatibility methods and the Store use the same authoritative implementation.
	require.NoError(t, pg.SetSetting("settings-shared-test", "legacy"))
	v, ok, err = store.GetSetting("settings-shared-test")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "legacy", v)
	require.NoError(t, store.SetSetting("settings-shared-test", ""))
	v, ok, err = pg.GetSetting("settings-shared-test")
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, v)
	inserted, err := pg.InsertSettingIfAbsent("settings-shared-test", "unchanged")
	require.NoError(t, err)
	require.False(t, inserted)

	// Conflicting upserts must keep the database's unique-key guarantee.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() { errs <- store.SetSetting("settings-concurrent-test", strconv.Itoa(i)) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	count, err := pg.Core.NewSelect().Table("settings").Where("key = ?", "settings-concurrent-test").Count(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, count)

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
	releaseSearch, err := settingsruntime.Bind(cfg, &f.searchState.State)
	require.NoError(t, err)
	t.Cleanup(releaseSearch)
	for i := range 2 {
		s, err := New(cfg)
		require.NoError(t, err)
		require.Same(t, models, s.(*service).models)
		before, err := s.Get(t.Context())
		require.NoError(t, err)
		require.Equal(t, i > 0, before.LLMRecord, "construction must preserve the shared recording state")
		out, err := s.Update(t.Context(), dto.SettingsPatch{NotifyBaseURL: ptr(" https://example.com/// "), NotifyDigestMins: ptr(15), LLMRecord: ptr(true)})
		require.NoError(t, err)
		require.Equal(t, "https://example.com", out.NotifyBaseURL)
		require.Equal(t, 15, out.NotifyDigestMins)
		require.True(t, out.LLMRecord)
		require.True(t, models.RecordingEnabled())
	}
	s, err := New(cfg)
	require.NoError(t, err)
	_, err = s.Update(t.Context(), dto.SettingsPatch{NotifyEnabled: ptr(false), NotifyBaseURL: ptr("invalid")})
	require.Error(t, err)
	require.False(t, store.GetBool(settingNotifyEnabled, true))
}
