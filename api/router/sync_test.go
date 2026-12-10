package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/assetsync"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestSyncRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	for range 2 {
		h, err := assetsync.New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		registerSyncRoutes(mux, h)
		for _, tc := range []struct{ method, path string }{
			{"GET", "status"}, {"POST", "datasource"}, {"GET", "projects"}, {"GET", "tasks"}, {"POST", "sync"},
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/sync/scopesentry/"+tc.path, nil))
			require.Equal(t, 503, w.Code)
			require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/sync/scopesentry/sync", nil))
		require.Equal(t, 405, w.Code)
	}
}
