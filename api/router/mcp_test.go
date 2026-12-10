package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/mcp"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestMCPRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	for range 2 {
		h, err := mcp.New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		registerMCPRoutes(mux, h)
		for _, tc := range []struct{ method, path string }{
			{"GET", "/api/mcp"}, {"POST", "/api/mcp"}, {"DELETE", "/api/mcp/bad"}, {"GET", "/api/mcp/7/tools"}, {"POST", "/api/mcp/7/refresh"},
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			require.Equal(t, 503, w.Code, tc.path)
			require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/mcp", nil))
		require.Equal(t, 405, w.Code)
	}
}
