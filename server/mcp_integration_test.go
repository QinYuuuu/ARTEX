package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mcphandler "github.com/Autumn-27/artex/api/handler/mcp"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestMCPHTTPIntegration(t *testing.T) {
	pg := tests.InitSharedTestDB(t)
	var discovered, closed atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			closed.Add(1)
			w.WriteHeader(204)
			return
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if req.ID == 0 {
			w.WriteHeader(202)
			return
		}
		var result any = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
		if req.Method == "tools/list" {
			discovered.Add(1)
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "description"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "fixture")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer endpoint.Close()
	cfg := &config.Config{}
	h, err := mcphandler.New(cfg)
	require.NoError(t, err)
	call := func(fn http.HandlerFunc, method, id, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		fn(w, r)
		return w
	}
	body, _ := json.Marshal(map[string]any{"name": "local", "transport": "http", "url": endpoint.URL, "enabled": true})
	w := call(h.Save, "POST", "", string(body))
	require.Equal(t, 200, w.Code, w.Body.String())
	var saved struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &saved))
	require.Positive(t, saved.ID)
	id := strconv.FormatInt(saved.ID, 10)
	require.EqualValues(t, 1, discovered.Load())
	require.EqualValues(t, 1, closed.Load())
	w = call(h.Tools, "GET", id, "")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"tools":[{"name":"mcp__local__echo","description":"description"}]}`, w.Body.String())
	// Repeated handlers borrow the same store without opening connections.
	_, err = mcphandler.New(cfg)
	require.NoError(t, err)
	require.EqualValues(t, 1, discovered.Load())
	body, _ = json.Marshal(map[string]any{"id": saved.ID, "name": "local", "transport": "http", "url": endpoint.URL, "enabled": false})
	w = call(h.Save, "POST", "", string(body))
	require.Equal(t, 200, w.Code)
	require.EqualValues(t, 1, discovered.Load())
	w = call(h.Refresh, "POST", id, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.EqualValues(t, 2, discovered.Load())
	require.EqualValues(t, 2, closed.Load())
	w = call(h.Refresh, "POST", "bad", "")
	require.Equal(t, 404, w.Code)
	// Saving an enabled but incomplete endpoint succeeds even when discovery fails.
	w = call(h.Save, "POST", "", `{"name":"incomplete","transport":"http","enabled":true}`)
	require.Equal(t, 200, w.Code)
	var incomplete struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &incomplete))
	w = call(h.Refresh, "POST", strconv.FormatInt(incomplete.ID, 10), "")
	require.Equal(t, 502, w.Code)
	w = call(h.Delete, "DELETE", id, "")
	require.Equal(t, 200, w.Code)
	w = call(h.Tools, "GET", id, "")
	require.JSONEq(t, `{"tools":[]}`, w.Body.String())
	require.NoError(t, pg.BunDB.PingContext(t.Context()))
}

func TestMCPStartupDiscoveryShutdownWaitsForClient(t *testing.T) {
	pg := tests.InitSharedTestDB(t)
	listing := make(chan struct{})
	released := make(chan struct{})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			close(released)
			w.WriteHeader(204)
			return
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if req.ID == 0 {
			w.WriteHeader(202)
			return
		}
		if req.Method == "tools/list" {
			close(listing)
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "fixture")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": "2025-06-18"}})
	}))
	defer endpoint.Close()
	_, err := db.NewMCPStoreWithDB(pg).Save(context.Background(), &db.MCPServer{Name: "blocking", Transport: "http", URL: endpoint.URL, Enabled: true})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := testServer(&Runtime{life: &Lifetime{}, pg: pg, ctx: ctx})
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	s.life.cron.StartMCPDiscovery(s.ctx, cfg)
	select {
	case <-listing:
	case <-time.After(5 * time.Second):
		t.Fatal("startup discovery did not start")
	}
	done := make(chan struct{})
	go func() {
		s.shutdownForTest()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not wait and finish")
	}
	select {
	case <-released:
	default:
		t.Fatal("server stopped before discovery client cleanup")
	}
	require.NoError(t, pg.BunDB.PingContext(t.Context()), "server shutdown must not close the borrowed database")
	require.Same(t, pg, db.GetDB(), "server shutdown must not unpublish the shared database")
}
