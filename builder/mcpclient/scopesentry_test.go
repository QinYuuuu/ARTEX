package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestScopeSentryHTTPProtocolAndRawEnvelopes(t *testing.T) {
	var mu sync.Mutex
	payload := `{"result":{"All":[{"id":"project","custom":true}]},"tag":{"all":1}}`
	fail := false
	calls := make(chan map[string]any, 16)
	var closed, probed atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "key" {
			http.Error(w, "missing key", 401)
			return
		}
		if r.Method == "DELETE" {
			closed.Add(1)
			w.WriteHeader(204)
			return
		}
		var req struct {
			ID     int            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if req.ID == 0 {
			w.WriteHeader(202)
			return
		}
		result := map[string]any{"protocolVersion": "2025-06-18"}
		if req.Method == "tools/list" {
			probed.Add(1)
			result = map[string]any{"tools": []any{}}
		}
		if req.Method == "tools/call" {
			calls <- req.Params
			mu.Lock()
			body, isError := payload, fail
			mu.Unlock()
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": body}}, "isError": isError}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "fixture")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer endpoint.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// The source protocol remains HTTP even if the MCP row's transport differs.
	client, err := NewFactory().ConnectScopeSentry(ctx, dto.MCPServer{Name: "ScopeSentry", Transport: "sse", URL: endpoint.URL, Env: json.RawMessage(`{"X-API-Key":"key"}`)})
	require.NoError(t, err)
	require.NoError(t, client.Probe(ctx))
	require.EqualValues(t, 1, probed.Load())
	out, err := client.Projects(ctx, dto.AssetSyncQuery{Page: 2, Size: 17, Search: "query"})
	require.NoError(t, err)
	require.JSONEq(t, `[{"id":"project","custom":true}]`, string(out.Projects))
	require.Equal(t, map[string]int{"all": 1}, out.Tag)
	require.Equal(t, map[string]any{"name": "list_projects_data", "arguments": map[string]any{"pageIndex": float64(2), "pageSize": float64(17), "search": "query"}}, <-calls)
	setPayload := func(value string) { mu.Lock(); payload = value; mu.Unlock() }
	for _, tc := range []struct{ text, want string }{{`{}`, `[]`}, {`{"result":{"All":null}}`, `null`}} {
		setPayload(tc.text)
		out, err := client.Projects(ctx, dto.AssetSyncQuery{Page: 1, Size: 50})
		require.NoError(t, err)
		require.JSONEq(t, tc.want, string(out.Projects))
		require.Nil(t, out.Tag)
		<-calls
	}
	for _, tc := range []struct{ text, want string }{{`{}`, `[]`}, {`{"list":null}`, `null`}, {`{"list":[{"name":"task"}]}`, `[{"name":"task"}]`}} {
		setPayload(tc.text)
		out, err := client.Tasks(ctx, dto.AssetSyncQuery{Page: 1, Size: 50})
		require.NoError(t, err)
		require.JSONEq(t, tc.want, string(out.Tasks))
		args := <-calls
		require.Equal(t, "list_tasks", args["name"])
		require.NotContains(t, args["arguments"], "search")
	}
	setPayload(`{"name":"Acme","target":" a.example.com\n "}`)
	project, err := client.Project(ctx, "id")
	require.NoError(t, err)
	require.Equal(t, dto.ScopeSentryProject{Name: "Acme", Target: " a.example.com\n "}, project)
	require.Equal(t, map[string]any{"name": "get_project", "arguments": map[string]any{"id": "id"}}, <-calls)
	setPayload(`{"list":[{"host":"a.example.com","extra":true}]}`)
	items, err := client.Assets(ctx, dto.ScopeSentryAssetQuery{Type: "subdomain", Page: 3, Size: 20, Filter: map[string]any{"project": []string{"id"}}})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.JSONEq(t, `{"host":"a.example.com","extra":true}`, string(items[0]))
	require.Equal(t, map[string]any{"name": "list_assets", "arguments": map[string]any{"asset_type": "subdomain", "pageIndex": float64(3), "pageSize": float64(20), "filter": map[string]any{"project": []any{"id"}}}}, <-calls)
	setPayload(`{`)
	_, err = client.Projects(ctx, dto.AssetSyncQuery{})
	require.ErrorContains(t, err, "解析项目列表失败: ")
	<-calls
	_, err = client.Tasks(ctx, dto.AssetSyncQuery{})
	require.ErrorContains(t, err, "解析任务列表失败: ")
	<-calls
	_, err = client.Project(ctx, "id")
	require.Error(t, err)
	<-calls
	_, err = client.Assets(ctx, dto.ScopeSentryAssetQuery{})
	require.Error(t, err)
	<-calls
	mu.Lock()
	fail = true
	mu.Unlock()
	_, err = client.Projects(ctx, dto.AssetSyncQuery{})
	require.ErrorContains(t, err, "list_projects_data 失败: ")
	<-calls
	_, err = client.Tasks(ctx, dto.AssetSyncQuery{})
	require.ErrorContains(t, err, "list_tasks 失败: ")
	<-calls
	require.NoError(t, client.Close())
	require.EqualValues(t, 1, closed.Load())
}
func TestScopeSentryConnectFailure(t *testing.T) {
	_, err := NewFactory().ConnectScopeSentry(t.Context(), dto.MCPServer{URL: ":bad"})
	require.Error(t, err)
}
