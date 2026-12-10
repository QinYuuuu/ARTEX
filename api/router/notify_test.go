package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	notifyhandler "github.com/Autumn-27/artex/api/handler/notify"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/notify"
	"github.com/stretchr/testify/require"
)

func TestNotifyRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	for range 2 {
		h, err := notifyhandler.New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		registerNotifyRoutes(mux, h)
		for _, tc := range []struct{ method, path string }{
			{"GET", "/api/notify/meta"}, {"GET", "/api/notify/channels"}, {"POST", "/api/notify/channels"},
			{"PATCH", "/api/notify/channels/bad"}, {"DELETE", "/api/notify/channels/bad"}, {"POST", "/api/notify/channels/bad/test"},
			{"GET", "/api/notify/deliveries"}, {"POST", "/api/notify/deliveries/bad/retry"},
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader("{")))
			require.Equal(t, 503, w.Code, tc.path)
			require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/notify/channels/7", nil))
		require.Equal(t, 405, w.Code)
	}
}

// This exercises the real Router → Handler → Component → Store path using an
// isolated container, including the existing disable transaction and retry state machine.
func TestNotifyRoutesPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := notifyhandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerNotifyRoutes(mux, h)
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
		return w
	}
	require.JSONEq(t, `{"channels":[]}`, request("GET", "/api/notify/channels", "", 200).Body.String())
	require.JSONEq(t, `{"deliveries":[],"total":0,"page":1,"page_size":50}`, request("GET", "/api/notify/deliveries", "", 200).Body.String())
	t.Setenv(notify.AllowLocalTargetsEnv, "1")
	messages := make(chan map[string]any, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg map[string]any
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		messages <- msg
		fmt.Fprint(w, `{"errcode":0}`)
	}))
	t.Cleanup(hook.Close)
	raw, err := json.Marshal(map[string]any{"name": "channel", "kind": "dingtalk", "rate_per_min": 0, "config": map[string]any{"webhook": hook.URL, "secret": "secret-value"}})
	require.NoError(t, err)
	var created struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(request("POST", "/api/notify/channels", string(raw), 200).Body.Bytes(), &created))
	path := fmt.Sprintf("/api/notify/channels/%d", created.ID)
	var list struct {
		Channels []dto.NotifyChannel `json:"channels"`
	}
	w := request("GET", "/api/notify/channels", "", 200)
	require.NotContains(t, w.Body.String(), "secret-value")
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Channels, 1)
	require.Equal(t, 0, list.Channels[0].RatePerMin)
	require.True(t, list.Channels[0].Enabled)
	raw, err = json.Marshal(map[string]any{"name": "renamed", "config": list.Channels[0].Config})
	require.NoError(t, err)
	request("PATCH", path, string(raw), 200)
	row, err := pg.NotificationChannelByID(t.Context(), created.ID)
	require.NoError(t, err)
	require.Equal(t, "renamed", row.Name)
	require.Contains(t, string(row.Config), "secret-value")
	require.NoError(t, pg.SetSetting("notify_public_base_url", "https://public.example///"))
	require.NoError(t, pg.SetSetting("notify_digest_interval_min", "15"))
	request("POST", path+"/test", "", 200)
	msg := <-messages
	require.Equal(t, "actionCard", msg["msgtype"])
	require.Equal(t, "https://public.example", msg["actionCard"].(map[string]any)["singleURL"])
	var count int
	require.NoError(t, pg.QueryRow(`SELECT count(*) FROM notification_events`).Scan(&count))
	require.Zero(t, count, "test message must bypass the queue")
	// Both pending and already claimed deliveries are skipped when disabling.
	for i := range 2 {
		_, err := pg.AddNotificationEvent(t.Context(), notify.EventFindingCreated, int64(9007199254740993+i), notify.Snapshot{Name: "finding", Severity: "high"})
		require.NoError(t, err)
	}
	_, n, err := pg.FanOutPendingEvents(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	claimed, err := pg.ClaimRealtimeDeliveries(t.Context(), created.ID, 1, time.Minute)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	request("PATCH", path, `{"enabled":false}`, 200)
	var page dto.NotifyDeliveryPage
	w = request("GET", fmt.Sprintf("/api/notify/deliveries?channel_id=%d&page_size=999", created.ID), "", 200)
	require.Contains(t, w.Body.String(), `"finding_id":"9007199254740993"`)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Equal(t, 999, page.PageSize)
	require.Equal(t, 2, page.Total)
	for _, d := range page.Deliveries {
		require.Equal(t, db.NotifyStateSkipped, d.State)
		require.Equal(t, "finding", d.Title)
		require.Equal(t, "high", d.Severity)
	}
	retry := fmt.Sprintf("/api/notify/deliveries/%d/retry", claimed[0].ID)
	request("POST", retry, "", 200)
	request("POST", retry, "", 400)
	var state, lastError string
	var attempts int
	require.NoError(t, pg.QueryRow(`SELECT state,attempts,last_error FROM notification_deliveries WHERE id=$1`, claimed[0].ID).Scan(&state, &attempts, &lastError))
	require.Equal(t, db.NotifyStatePending, state)
	require.Zero(t, attempts)
	require.Empty(t, lastError)
	var meta dto.NotifyMeta
	require.NoError(t, json.Unmarshal(request("GET", "/api/notify/meta", "", 200).Body.Bytes(), &meta))
	require.Equal(t, "15", meta.DigestIntervalMin)
	require.Equal(t, 30, meta.Defaults.DigestIntervalMin)
	require.Equal(t, 1, meta.Stats.Channels)
	require.Zero(t, meta.Stats.ChannelsOn)
	require.Equal(t, 1, meta.Stats.Pending)
	// A failed skip must roll back the enable/disable transaction, while the
	// preceding configuration save remains committed, as in the legacy API.
	request("PATCH", path, `{"enabled":true}`, 200)
	_, err = pg.Exec(`ALTER TABLE notification_deliveries ADD CONSTRAINT test_no_skip CHECK (state <> 'skipped') NOT VALID`)
	require.NoError(t, err)
	request("PATCH", path, `{"enabled":false,"name":"saved-before-toggle"}`, 500)
	row, err = pg.NotificationChannelByID(t.Context(), created.ID)
	require.NoError(t, err)
	require.True(t, row.IsEnabled())
	require.Equal(t, "saved-before-toggle", row.Name)
	_, err = pg.Exec(`ALTER TABLE notification_deliveries DROP CONSTRAINT test_no_skip`)
	require.NoError(t, err)
	request("DELETE", path, "", 200)
	require.NoError(t, pg.QueryRow(`SELECT count(*) FROM notification_deliveries`).Scan(&count))
	require.Zero(t, count)
	request("PATCH", path, "{", 404)
	request("DELETE", path, "", 404)
	request("POST", path+"/test", "", 404)
	request("POST", retry, "", 400)
}
