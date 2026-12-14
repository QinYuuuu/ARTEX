package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	transport "github.com/Autumn-27/artex/builder/notify"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func validInput() dto.NotifyChannelInput {
	return dto.NotifyChannelInput{Name: ptr("  channel  "), Kind: ptr(transport.KindDingTalk), Config: map[string]any{"webhook": "https://example.com/hook", "secret": "stored-secret"}}
}

func storedChannel() *db.NotificationChannel {
	return &db.NotificationChannel{ID: 7, Name: "original", Kind: transport.KindDingTalk, Enabled: ptr(true), Mode: db.NotifyModeDigest, RatePerMin: 17, Config: json.RawMessage(`{"webhook":"https://example.com/hook","secret":"stored-secret"}`), Filter: json.RawMessage(`{"min_severity":"high"}`)}
}

func requireKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}

func TestCreateDefaultsAndExplicitZero(t *testing.T) {
	for _, rate := range []*int{nil, ptr(0), ptr(12)} {
		store := mocks.NewMockNotificationStore(t)
		s := &service{store: store}
		in := validInput()
		in.RatePerMin = rate
		in.Enabled = ptr(false)
		want := 20
		if rate != nil {
			want = *rate
		}
		store.EXPECT().SaveChannel(mock.Anything, mock.MatchedBy(func(ch *db.NotificationChannel) bool {
			return ch.Name == "channel" && ch.Kind == transport.KindDingTalk && ch.Mode == db.NotifyModeRealtime && ch.RatePerMin == want && ch.Enabled != nil && !*ch.Enabled
		})).Return(int64(7), nil).Once()
		id, err := s.CreateChannel(t.Context(), in)
		require.NoError(t, err)
		require.Equal(t, int64(7), id)
	}
}

func TestInvalidCreateNeverWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*dto.NotifyChannelInput)
	}{
		{"kind", func(v *dto.NotifyChannelInput) { v.Kind = ptr("unknown") }},
		{"name", func(v *dto.NotifyChannelInput) { v.Name = ptr("  ") }},
		{"config", func(v *dto.NotifyChannelInput) { v.Config = nil }},
		{"mode", func(v *dto.NotifyChannelInput) { v.Mode = ptr("other") }},
		{"rate", func(v *dto.NotifyChannelInput) { v.RatePerMin = ptr(-1) }},
		{"filter", func(v *dto.NotifyChannelInput) { v.Filter = &dto.NotifyFilter{MinSeverity: "hgih"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mocks.NewMockNotificationStore(t)
			s := &service{store: store}
			in := validInput()
			tc.change(&in)
			_, err := s.CreateChannel(t.Context(), in)
			requireKind(t, err, apperrors.Invalid)
		})
	}
}

func TestUpdateCredentialsAndOmittedFields(t *testing.T) {
	for _, cfg := range []map[string]any{nil, {"secret": ""}, {"secret": transport.MaskedPrefix + "secret", "webhook": transport.MaskedPrefix + "hook"}} {
		store := mocks.NewMockNotificationStore(t)
		s := &service{store: store}
		current := storedChannel()
		store.EXPECT().Channel(mock.Anything, int64(7)).Return(current, nil).Once()
		store.EXPECT().SaveChannel(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, ch *db.NotificationChannel) (int64, error) {
			require.Equal(t, current.Name, ch.Name)
			require.Equal(t, current.Mode, ch.Mode)
			require.Equal(t, current.RatePerMin, ch.RatePerMin)
			require.Equal(t, current.Filter, ch.Filter)
			require.True(t, ch.IsEnabled())
			if cfg != nil && cfg["secret"] == "" {
				require.JSONEq(t, `{"webhook":"https://example.com/hook"}`, string(ch.Config))
			} else {
				require.JSONEq(t, string(current.Config), string(ch.Config))
			}
			return ch.ID, nil
		}).Once()
		id, err := s.UpdateChannel(t.Context(), 7, dto.NotifyChannelInput{Config: cfg})
		require.NoError(t, err)
		require.Equal(t, int64(7), id)
	}
}

func TestUpdateDestinationAndKindRequireCredentials(t *testing.T) {
	for _, in := range []dto.NotifyChannelInput{
		{Config: map[string]any{"webhook": "https://changed.example/hook"}},
		{Kind: ptr(transport.KindTelegram)},
		{Filter: &dto.NotifyFilter{MinSeverity: "invalid"}},
		{Name: ptr(" ")}, {RatePerMin: ptr(-1)}, {Mode: ptr("unknown")},
	} {
		store := mocks.NewMockNotificationStore(t)
		s := &service{store: store}
		store.EXPECT().Channel(mock.Anything, int64(7)).Return(storedChannel(), nil).Once()
		_, err := s.UpdateChannel(t.Context(), 7, in)
		requireKind(t, err, apperrors.Invalid)
	}
}

func TestUpdateDisableOrderingAndFailures(t *testing.T) {
	for _, stage := range []string{"success", "save", "switch"} {
		t.Run(stage, func(t *testing.T) {
			store := mocks.NewMockNotificationStore(t)
			s := &service{store: store}
			read := store.EXPECT().Channel(mock.Anything, int64(7)).Return(storedChannel(), nil).Once()
			failure := errors.New("database failed")
			var saveErr, switchErr error
			if stage == "save" {
				saveErr = failure
			}
			if stage == "switch" {
				switchErr = failure
			}
			save := store.EXPECT().SaveChannel(mock.Anything, mock.MatchedBy(func(ch *db.NotificationChannel) bool { return ch.Name == "updated" && ch.IsEnabled() })).Return(int64(7), saveErr).Once().NotBefore(read)
			if stage != "save" {
				store.EXPECT().SetChannelEnabled(mock.Anything, int64(7), false).Return(switchErr).Once().NotBefore(save)
			}
			_, err := s.UpdateChannel(t.Context(), 7, dto.NotifyChannelInput{Name: ptr("updated"), Enabled: ptr(false)})
			if stage == "success" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, failure)
			}
		})
	}
}

func TestReadModelsAndMeta(t *testing.T) {
	store := mocks.NewMockNotificationStore(t)
	settings := mocks.NewMockSettingsStore(t)
	s := &service{store: store, settings: settings}
	store.EXPECT().Channels(mock.Anything).Return([]*db.NotificationChannel{storedChannel()}, nil).Once()
	channels, err := s.ListChannels(t.Context())
	require.NoError(t, err)
	require.Len(t, channels, 1)
	require.Equal(t, "high", channels[0].Filter.MinSeverity)
	require.Contains(t, channels[0].Config["secret"], transport.MaskedPrefix)
	raw, err := json.Marshal(channels)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "stored-secret")
	store.EXPECT().Channels(mock.Anything).Return(nil, nil).Once()
	channels, err = s.ListChannels(t.Context())
	require.NoError(t, err)
	require.NotNil(t, channels)
	require.Empty(t, channels)
	settings.EXPECT().GetSetting("notify_public_base_url").Return("https://example.com/", true, nil).Once()
	settings.EXPECT().GetSetting("notify_digest_interval_min").Return("15", true, nil).Once()
	store.EXPECT().Stats(mock.Anything).Return(&dto.NotifyStats{Pending: 3}, nil).Once()
	settings.EXPECT().GetBool("notify_enabled", true).Return(false).Once()
	meta, err := s.Meta(t.Context())
	require.NoError(t, err)
	require.Equal(t, "15", meta.DigestIntervalMin)
	require.Equal(t, 30, meta.Defaults.DigestIntervalMin)
	require.Equal(t, 3, meta.Stats.Pending)
	require.False(t, meta.Enabled)
	require.Len(t, meta.Kinds, len(transport.Kinds()))
	q := dto.NotifyDeliveryQuery{ChannelID: 7, Page: 2, PageSize: 999}
	store.EXPECT().Deliveries(mock.Anything, q).Return([]*db.NotificationDelivery{
		{FindingID: 123, Snapshot: json.RawMessage(`{"name":"name","vulnclass":"fallback","severity":"high"}`)},
		{Snapshot: json.RawMessage(`{"vulnclass":"fallback"}`)},
		{Snapshot: json.RawMessage(`{`)},
	}, 3, nil).Once()
	page, err := s.ListDeliveries(t.Context(), q)
	require.NoError(t, err)
	require.Equal(t, 999, page.PageSize)
	require.Equal(t, "name", page.Deliveries[0].Title)
	require.Equal(t, "high", page.Deliveries[0].Severity)
	require.Equal(t, "fallback", page.Deliveries[1].Title)
	require.Empty(t, page.Deliveries[2].Title)
}

func TestLookupAndRetryErrors(t *testing.T) {
	store := mocks.NewMockNotificationStore(t)
	s := &service{store: store}
	store.EXPECT().Channel(mock.Anything, int64(7)).Return(nil, fmt.Errorf("wrapped: %w", db.ErrNotificationChannelNotFound)).Once()
	requireKind(t, s.CheckChannel(t.Context(), 7), apperrors.NotFound)
	store.EXPECT().DeleteChannel(mock.Anything, int64(7)).Return(db.ErrNotificationChannelNotFound).Once()
	requireKind(t, s.DeleteChannel(t.Context(), 7), apperrors.NotFound)
	store.EXPECT().RetryDelivery(mock.Anything, int64(7)).Return(errors.New("database failed")).Once()
	requireKind(t, s.RetryDelivery(t.Context(), 7), apperrors.Invalid)
	requireKind(t, (&service{}).Ready(t.Context()), apperrors.Unavailable)
}

func TestTestChannelUsesLocalTransport(t *testing.T) {
	t.Setenv(transport.AllowLocalTargetsEnv, "1")
	for _, success := range []bool{true, false} {
		var payload map[string]any
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			if success {
				fmt.Fprint(w, `{"errcode":0}`)
			} else {
				fmt.Fprint(w, `{"errcode":42,"errmsg":"rejected"}`)
			}
		}))
		t.Cleanup(hook.Close)
		store := mocks.NewMockNotificationStore(t)
		settings := mocks.NewMockSettingsStore(t)
		s := &service{store: store, settings: settings}
		ch := storedChannel()
		ch.Config, _ = json.Marshal(map[string]any{"webhook": hook.URL})
		ch.Enabled = ptr(false)
		store.EXPECT().Channel(mock.Anything, int64(7)).Return(ch, nil).Once()
		settings.EXPECT().GetSetting("notify_public_base_url").Return("https://example.com///", true, nil).Once()
		result, err := s.TestChannel(t.Context(), 7)
		if success {
			require.NoError(t, err)
			require.True(t, result.OK)
			require.GreaterOrEqual(t, result.LatencyMS, int64(0))
		} else {
			requireKind(t, err, apperrors.Upstream)
			require.ErrorContains(t, err, "rejected")
		}
		require.Equal(t, "actionCard", payload["msgtype"])
		card := payload["actionCard"].(map[string]any)
		require.Equal(t, "https://example.com", card["singleURL"])
	}
}
