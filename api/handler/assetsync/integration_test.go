package assetsync_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	synchandler "github.com/Autumn-27/artex/api/handler/assetsync"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestAssetSyncHTTPIntegration(t *testing.T) {
	pg := tests.InitTestDB(t)
	var connected, closed, assetPages atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "fixture-key" {
			http.Error(w, "missing API key", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete {
			closed.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.ID == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			connected.Add(1)
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "list_assets", "description": "fixture assets"}}}
		case "tools/call":
			var payload string
			switch req.Params.Name {
			case "list_projects_data":
				payload = `{"result":{"All":[{"id":"p1","name":"Sync Corp"}]},"tag":{"All":1}}`
			case "list_tasks":
				payload = `{"list":[{"id":"t1"}]}`
			case "get_project":
				payload = `{"name":"Sync Corp","target":" example.com\n\n"}`
			case "list_assets":
				assetPages.Add(1)
				payload = `{"list":[]}`
				if req.Params.Arguments["pageIndex"] == float64(1) {
					switch req.Params.Arguments["asset_type"] {
					case "subdomain":
						payload = `{"list":[{"host":"a.example.com","type":"A","value":["203.0.113.5"],"ip":["203.0.113.5"]},{"host":17}]}`
					case "asset":
						payload = `{"list":[{"service":"http","url":"https://a.example.com","status":200,"ip":"203.0.113.5"}]}`
					case "app":
						payload = `{"list":[{"name":"Fixture App","category":"web"}]}`
					}
				}
			default:
				http.Error(w, "unexpected tool", http.StatusBadRequest)
				return
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": payload}}}
		default:
			http.Error(w, "unexpected method", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "fixture")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer endpoint.Close()
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := synchandler.New(cfg)
	require.NoError(t, err)
	_, err = synchandler.New(cfg)
	require.NoError(t, err)
	require.Zero(t, connected.Load(), "constructing components must not connect")
	call := func(fn http.HandlerFunc, method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		fn(w, httptest.NewRequest(method, "/", strings.NewReader(body)))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w
	}
	body, err := json.Marshal(dto.AssetSyncDatasource{URL: endpoint.URL, APIKey: "fixture-key"})
	require.NoError(t, err)
	call(h.Configure, http.MethodPost, string(body))
	require.EqualValues(t, 1, connected.Load())
	require.Equal(t, connected.Load(), closed.Load())
	w := call(h.Status, http.MethodGet, "")
	var status dto.AssetSyncStatus
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &status))
	require.True(t, status.Exists && status.Configured && status.Enabled && status.Reachable)
	require.NotEmpty(t, status.Tools, "configuration discovery must populate the cache")
	require.NotContains(t, w.Body.String(), "fixture-key")
	w = call(h.Projects, http.MethodGet, "")
	require.JSONEq(t, `{"projects":[{"id":"p1","name":"Sync Corp"}],"tag":{"All":1}}`, w.Body.String())
	w = call(h.Tasks, http.MethodGet, "")
	require.JSONEq(t, `{"tasks":[{"id":"t1"}]}`, w.Body.String())
	before := connected.Load()
	w = call(h.Run, http.MethodPost, `{"dimension":"project","targets":["p1"],"asset_types":["subdomain","service","app","unknown"],"create_company":true,"page_size":2}`)
	var result dto.AssetSyncResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, map[string]int{"subdomain": 1, "ip": 1, "service": 1, "app": 1}, result.Synced)
	require.Equal(t, []string{"Sync Corp"}, result.Companies)
	require.Equal(t, []string{"未知资产类型，已跳过: unknown"}, result.Warnings)
	require.Len(t, result.Errors, 1)
	require.Contains(t, result.Errors[0], "subdomain 解析失败")
	require.Equal(t, before+1, connected.Load(), "all targets/pages share the request's client")
	require.EqualValues(t, 4, assetPages.Load())
	require.Equal(t, connected.Load(), closed.Load(), "every request must close its connection")

	companies := db.NewCompanyStoreWithDB(pg)
	company, err := companies.GetCompanyByName("Sync Corp")
	require.NoError(t, err)
	require.NotNil(t, company)
	scope, err := companies.GetScope(company.ID)
	require.NoError(t, err)
	require.Len(t, scope, 1)
	require.Equal(t, "example.com", scope[0].Domain)
	require.Equal(t, "scopesentry:Sync Corp", scope[0].Reason)
	assets := db.NewAssetStoreWithDB(pg)
	rows, err := assets.QueryByCompany(company.ID, "subdomain", 10, 0)
	require.NoError(t, err)
	// HTTP service insertion also registers a host without a DNS record type.
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Equal(t, "a.example.com", row.Domain)
		require.Equal(t, company.ID, *row.CompanyID)
	}
	for typ, want := range map[string]int{"subdomain": 2, "ip": 1, "app": 1, "service": 1} {
		count, err := assets.CountByType(typ)
		require.NoError(t, err)
		require.Equal(t, want, count, typ)
	}
	require.NoError(t, pg.PingContext(t.Context()), "request clients must not close the shared database")
}
