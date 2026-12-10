package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	visibilityhandler "github.com/Autumn-27/artex/api/handler/visibility"
	"github.com/Autumn-27/artex/api/middleware"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func visibilityAPI(t *testing.T, cfg *config.Config) (http.Handler, string) {
	t.Helper()
	h, err := visibilityhandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerVisibilityRoutes(mux, h)
	key := []byte("visibility-test-signing-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	return middleware.CORS(middleware.RequireAuth(key, mux)), token
}

func visibilityRequest(api http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	return w
}

func TestVisibilityRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := visibilityhandler.New(cfg)
	require.Error(t, err)
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	for range 2 {
		api, token := visibilityAPI(t, cfg)
		for _, tc := range []struct{ method, path string }{
			{"GET", "/api/agents/planner/visibility"}, {"PUT", "/api/agents/planner/visibility"},
			{"GET", "/api/visibility/mcp/9"}, {"POST", "/api/visibility/mcp/toggle"},
			{"GET", "/api/visibility/skill/123"}, {"POST", "/api/visibility/skill/toggle"},
		} {
			w := visibilityRequest(api, "", tc.method, tc.path, "{")
			require.Equal(t, 401, w.Code)
			w = visibilityRequest(api, token, "PATCH", tc.path, "{")
			require.Equal(t, 405, w.Code)
			w = visibilityRequest(api, token, tc.method, tc.path, "{")
			require.Equal(t, 503, w.Code, tc.path)
			require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
		}
		for _, path := range []string{"/api/visibility/tool/9", "/api/visibility/unknown/toggle", "/api/visibility/toggle"} {
			w := visibilityRequest(api, token, "POST", path, `{}`)
			require.Equal(t, 404, w.Code, path)
		}
	}
}

func TestVisibilityHTTPPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	api, token := visibilityAPI(t, cfg)
	id, found, err := pg.Visibility().FindAgentID(t.Context(), "planner")
	require.NoError(t, err)
	require.True(t, found)
	call := func(method, path, body string, status int, want string) {
		t.Helper()
		w := visibilityRequest(api, token, method, path, body)
		require.Equal(t, status, w.Code, w.Body.String())
		if want != "" {
			require.JSONEq(t, want, w.Body.String())
		}
	}
	call("PUT", "/api/agents/planner/visibility", `{}`, 200, `{"ok":true}`)
	call("GET", "/api/agents/planner/visibility", "", 200, `{"mcp":null,"skill":[]}`)
	call("PUT", "/api/agents/missing_visibility_agent/visibility", "{", 404, `{"error":"agent not found"}`)
	for range 2 {
		call("POST", "/api/visibility/mcp/toggle", fmt.Sprintf(`{"agent_id":"%d","resource_id":101,"visible":true}`, id), 200, `{"ok":true}`)
		call("POST", "/api/visibility/skill/toggle", fmt.Sprintf(`{"agent_id":"%d","skill_name":"123","visible":true}`, id), 200, `{"ok":true}`)
	}
	call("GET", "/api/visibility/mcp/101", "", 200, fmt.Sprintf(`{"agents":["%d"]}`, id))
	call("GET", "/api/visibility/skill/123", "", 200, fmt.Sprintf(`{"agents":["%d"]}`, id))
	call("GET", "/api/agents/planner/visibility", "", 200, `{"mcp":[101],"skill":["123"]}`)
	// Reconstructing handlers uses the same state and starts no runtime workers.
	api, token = visibilityAPI(t, cfg)
	call("POST", "/api/visibility/mcp/toggle", fmt.Sprintf(`{"agent_id":"%d","resource_id":101,"visible":false}`, id), 200, `{"ok":true}`)
	call("POST", "/api/visibility/skill/toggle", fmt.Sprintf(`{"agent_id":"%d","skill_name":"123","visible":false}`, id), 200, `{"ok":true}`)
	call("GET", "/api/visibility/mcp/101", "", 200, `{"agents":[]}`)
	call("GET", "/api/visibility/skill/123", "", 200, `{"agents":[]}`)
	call("PUT", "/api/agents/planner/visibility", `{"mcp":[101],"skill":["old"]}`, 200, `{"ok":true}`)
	// Preserve the two-transaction contract: MCP commits, Skill rolls back.
	call("PUT", "/api/agents/planner/visibility", `{"mcp":[202],"skill":["new","bad\u0000name"]}`, 500, "")
	call("GET", "/api/agents/planner/visibility", "", 200, `{"mcp":[202],"skill":["old"]}`)
	call("GET", "/api/visibility/mcp/101", "", 200, `{"agents":[]}`)
	call("GET", "/api/visibility/skill/old", "", 200, fmt.Sprintf(`{"agents":["%d"]}`, id))
	call("POST", "/api/visibility/skill/toggle", `{"agent_id":"-1","skill_name":"demo","visible":true}`, 500, "")
	call("POST", "/api/visibility/mcp/toggle", `{"agent_id":1,"resource_id":101,"visible":true}`, 400, "")
	require.NoError(t, pg.PingContext(t.Context()))
}
