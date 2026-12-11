package router

import (
	"github.com/Autumn-27/artex/api/handler/exploration"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/exploration"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExplorationRoutesMissingTask(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = legacy.Register(cfg, legacy.Bindings{
		ResolveTaskFunc: func(string) (dto.ExplorationTask, bool) { return dto.ExplorationTask{}, false },
		SubscribeFunc:   func(string) (<-chan db.Activity, func()) { t.Fatal("missing task must not subscribe"); return nil, nil },
	})
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := exploration.New(cfg, t.TempDir())
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerExplorationRoutes(mux, h)
	for _, tc := range []struct {
		path string
		code int
		body string
	}{
		{"frontier", 200, `[]`},
		{"findings?task=missing", 200, `[]`},
		{"findings?page=1", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/groups", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/asset-tree", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/stats", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/export?scope=selected", 400, `{"error":"no findings selected"}`},
		{"findings/bad", 400, `{"error":"bad finding id"}`},
		{"findings/1/lineage", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/1/retests", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/retests/active", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/1/traffic", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/1/traffic/2", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/1/traffic/2/body", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},

		{"intents?page=1", 200, `[]`},
		{"graph", 200, `{"nodes":[],"edges":[]}`},
		{"nodes?page=-1&size=7", 200, `{"items":[],"total":0,"page":-1,"size":7,"edges":[],"refs":{}}`},
		{"activity", 200, `{"items":[],"cursor":0}`},
		{"activity/history?session=invalid", 404, `{"error":"task not found"}`},
		{"activity/stream", 404, `{"error":"task not found"}`},
		{"activity/123", 404, `{"error":"no task"}`},
		{"main-sessions", 404, `{"error":"task not found"}`},
		{"tokens", 200, `{"workers":[],"sessions":[],"total":{"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0}}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/exploration/"+tc.path, nil))
			require.Equal(t, tc.code, w.Code)
			require.JSONEq(t, tc.body, w.Body.String())
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		})
	}
	for _, tc := range []struct {
		path string
		code int
		body string
	}{
		{"findings/1/retests", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"findings/1/deepen", 503, `{"error":"管理后台数据源(PostgreSQL)未连接"}`},
		{"main-session/new", 404, `{"error":"task not found"}`},
	} {
		t.Run("POST "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			request := httptest.NewRequest("POST", "/api/exploration/"+tc.path, strings.NewReader(`{"description":"dig"}`))
			mux.ServeHTTP(w, request)
			require.Equal(t, tc.code, w.Code)
			require.JSONEq(t, tc.body, w.Body.String())
		})
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/exploration/graph", nil))
	require.Equal(t, 405, w.Code)
}
