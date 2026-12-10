package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/statistics"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestStatisticsRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := statistics.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerStatisticsRoutes(mux, h)
	for _, tc := range []struct{ path, body string }{
		{"/api/commands/stats", `{"stats":[]}`},
		{"/api/tokens/usage", `{"by_profile":[],"daily":[]}`},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, tc.body, w.Body.String())
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/commands", nil))
	require.Equal(t, 503, w.Code)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/commands", nil))
	require.Equal(t, 405, w.Code)
}
