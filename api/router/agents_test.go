package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	agentshandler "github.com/Autumn-27/artex/api/handler/agents"
	"github.com/Autumn-27/artex/api/middleware"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/agents"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func agentsAPI(t *testing.T, cfg *config.Config) (http.Handler, string) {
	t.Helper()
	h, err := agentshandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerAgentRoutes(mux, h)
	key := []byte("agents-test-signing-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	return middleware.CORS(middleware.RequireAuth(key, mux)), token
}

func registerAgentsTestResources(t *testing.T, cfg *config.Config, pg *db.DB, refreshed *int) {
	t.Helper()
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = legacy.Register(cfg, legacy.Bindings{InvalidateProfilesFunc: func() {}, RefreshAgentsFunc: func() { *refreshed++ }})
	require.NoError(t, err)
	t.Cleanup(release)
}

func TestAgentRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := agentshandler.New(cfg)
	require.Error(t, err)
	refreshes := 0
	registerAgentsTestResources(t, cfg, nil, &refreshes)
	for range 2 {
		api, token := agentsAPI(t, cfg)
		for _, tc := range []struct{ method, path string }{
			{"GET", "/api/agents"}, {"POST", "/api/agents"},
			{"GET", "/api/agents/planner"}, {"PATCH", "/api/agents/planner"}, {"DELETE", "/api/agents/planner"},
			{"PUT", "/api/agents/planner/config"}, {"PUT", "/api/agents/planner/prompt"}, {"POST", "/api/agents/planner/prompt/reset"},
			{"PUT", "/api/agents/planner/wrapup"}, {"POST", "/api/agents/planner/wrapup/reset"},
			{"PUT", "/api/agents/planner/wrapup/task-timeout"}, {"POST", "/api/agents/planner/wrapup/task-timeout/reset"},
			{"GET", "/api/agents/planner/prompts"}, {"GET", "/api/agents/planner/variables"}, {"POST", "/api/agents/planner/prompt/preview"},
			{"GET", "/api/agents/planner/triggers"}, {"POST", "/api/agents/planner/triggers"}, {"PATCH", "/api/triggers/9"}, {"DELETE", "/api/triggers/9"},
		} {
			w := visibilityRequest(api, "", tc.method, tc.path, "{")
			require.Equal(t, 401, w.Code, tc.path)
			w = visibilityRequest(api, token, tc.method, tc.path, "{")
			require.Equal(t, 503, w.Code, tc.path)
			require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
			w = visibilityRequest(api, token, "TRACE", tc.path, "")
			require.Equal(t, 405, w.Code, tc.path)
		}
	}
	require.Zero(t, refreshes)
}

func TestAgentsHTTPPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	cfg := &config.Config{RuntimeID: t.Name()}
	refreshes := 0
	registerAgentsTestResources(t, cfg, pg, &refreshes)
	api, token := agentsAPI(t, cfg)
	call := func(method, path, body string, status int) string {
		t.Helper()
		w := visibilityRequest(api, token, method, path, body)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	// Lookup and built-in guards precede body decoding, even for malformed JSON.
	require.JSONEq(t, `{"error":"agent not found"}`, call("PUT", "/api/agents/missing/prompt", "{", 404))
	require.JSONEq(t, `{"error":"内置 agent 不可修改名称/描述"}`, call("PATCH", "/api/agents/planner", "{", 400))
	require.JSONEq(t, `{"error":"触发器仅支持自定义 agent"}`, call("POST", "/api/agents/planner/triggers", "{", 400))
	call("DELETE", "/api/agents/planner", "", 400)

	var created dto.Agent
	require.NoError(t, json.Unmarshal([]byte(call("POST", "/api/agents", `{"key":" custom ","name":" Custom ","description":" description "}`, 200)), &created))
	require.NotEmpty(t, created.ID)
	require.Equal(t, "Custom", created.Name)
	call("POST", "/api/agents", `{"key":"custom","name":"Custom"}`, 409)
	call("PATCH", "/api/agents/custom", `{"name":" Changed ","description":"new"}`, 200)
	var detail dto.AgentDetail
	require.NoError(t, json.Unmarshal([]byte(call("GET", "/api/agents/custom", "", 200)), &detail))
	require.Equal(t, "Changed", detail.Agent.Name)
	require.NotEmpty(t, detail.Prompt)
	require.Len(t, detail.Versions, 1)
	require.Nil(t, detail.Visibility.MCP)
	require.Equal(t, []string{}, detail.Visibility.Skill)
	require.Equal(t, []dto.AgentProfileChoice{}, detail.LLMProfiles)
	require.Contains(t, call("GET", "/api/agents", "", 200), `"key":"custom"`)

	require.JSONEq(t, `{"ok":true,"max_turns":-2,"run_seconds":-3}`, call("PUT", "/api/agents/custom/config", `{"max_turns":-2,"run_seconds":-3,"web_search":true,"interactive_shell":true,"trigger_run_mode":"parallel"}`, 200))
	a, err := pg.GetAgentByKey("custom")
	require.NoError(t, err)
	require.Zero(t, a.MaxTurns)
	require.Zero(t, a.RunSecs)
	require.True(t, a.WebSearch)
	require.True(t, a.InteractiveShell)
	require.Equal(t, "parallel", a.TriggerRunMode)
	require.Equal(t, "all", a.TriggerMergeMode)
	require.Equal(t, 5, a.TriggerMaxParallel)
	require.Equal(t, 1, refreshes)
	_, err = pg.Exec(`ALTER TABLE agents ADD CONSTRAINT test_agent_budget CHECK (run_seconds <> 77)`)
	require.NoError(t, err)
	call("PUT", "/api/agents/custom/config", `{"max_turns":7,"run_seconds":77}`, 500)
	a, err = pg.GetAgentByKey("custom")
	require.NoError(t, err)
	require.Equal(t, 7, a.MaxTurns)
	require.Zero(t, a.RunSecs)
	require.Equal(t, 1, refreshes, "failed writes must not publish a runtime refresh")

	call("PUT", "/api/agents/custom/prompt", `{"template":"{{.Unknown}}"}`, 400)
	require.JSONEq(t, `{"version":2}`, call("PUT", "/api/agents/custom/prompt", `{"template":"{{.Now}}","note":"edit"}`, 200))
	require.JSONEq(t, `{"rendered":"sample"}`, call("POST", "/api/agents/custom/prompt/preview", `{"sample":{"Now":"sample"}}`, 200))
	require.Contains(t, call("POST", "/api/agents/custom/prompt/preview", "{", 200), `"rendered":`)
	require.Contains(t, call("POST", "/api/agents/custom/prompt/preview", `{"template":"{{.Unknown}}"}`, 200), `"error":`)
	require.Contains(t, call("GET", "/api/agents/custom/prompts", "", 200), `"version":2`)
	require.Contains(t, call("GET", "/api/agents/custom/variables", "", 200), `"name":"Now"`)
	call("POST", "/api/agents/custom/prompt/reset", "", 400)
	call("POST", "/api/agents/planner/prompt/reset", "", 200)

	call("PUT", "/api/agents/custom/wrapup", `{"prompt":"wrap","max_turns":4}`, 200)
	call("PUT", "/api/agents/custom/wrapup", `{"prompt":"next"}`, 200)
	a, err = pg.GetAgentByKey("custom")
	require.NoError(t, err)
	require.Equal(t, 4, a.WrapupMaxTurns)
	require.Equal(t, "next", a.WrapupPrompt)
	call("POST", "/api/agents/custom/wrapup/reset", "", 200)
	call("PUT", "/api/agents/custom/wrapup/task-timeout", `{"prompt":"timeout","max_turns":8}`, 200)
	call("PUT", "/api/agents/custom/wrapup/task-timeout", `{"prompt":"changed"}`, 200)
	a, err = pg.GetAgentByKey("custom")
	require.NoError(t, err)
	require.Equal(t, 8, a.TaskTimeoutWrapupMaxTurns)
	call("POST", "/api/agents/custom/wrapup/task-timeout/reset", "", 200)

	require.JSONEq(t, `{"triggers":[]}`, call("GET", "/api/agents/custom/triggers", "", 200))
	call("POST", "/api/agents/custom/triggers", `{"interval_sec":-1}`, 400)
	var trigger dto.AgentTrigger
	require.NoError(t, json.Unmarshal([]byte(call("POST", "/api/agents/custom/triggers", `{"enabled":true,"on_task_create":true}`, 200)), &trigger))
	require.Equal(t, []string{}, trigger.ToolNames)
	path := fmt.Sprintf("/api/triggers/%d", trigger.ID)
	call("PATCH", path, `{"on_tool_call":true}`, 400)
	call("PATCH", path, `{"on_tool_call":true,"tool_names":["example"]}`, 200)
	require.Contains(t, call("GET", "/api/agents/custom/triggers", "", 200), `"tool_names":["example"]`)
	call("DELETE", path, "", 200)
	require.JSONEq(t, `{"deleted":"custom"}`, call("DELETE", "/api/agents/custom", "", 200))
	call("GET", "/api/agents/custom", "", 404)
	versions, err := pg.ListPromptVersions(a.ID)
	require.NoError(t, err)
	require.Empty(t, versions)
}
