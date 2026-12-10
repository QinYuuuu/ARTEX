package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func rpcResult(method string) any {
	if method == "initialize" {
		return map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
	}
	return map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "description", "inputSchema": map[string]any{"type": "object"}}}}
}

func TestFactoryHTTPAndTLS(t *testing.T) {
	var closed atomic.Int32
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			http.Error(w, "missing header", 401)
			return
		}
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
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "fixture")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": rpcResult(req.Method)})
	}))
	defer endpoint.Close()
	cfg := dto.MCPServer{Name: "local", Transport: "http", URL: endpoint.URL, Env: json.RawMessage(`{"Authorization":"Bearer fixture"}`)}
	factory := NewFactory()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := factory.Connect(ctx, cfg)
	require.Error(t, err)
	cfg.Insecure = true
	client, err := factory.Connect(ctx, cfg)
	require.NoError(t, err)
	tools, err := client.Tools(ctx)
	require.NoError(t, err)
	require.Len(t, tools, 1)
	require.Equal(t, "mcp__local__echo", tools[0].Name())
	require.Equal(t, "description", tools[0].Description())
	require.NoError(t, client.Close())
	require.EqualValues(t, 1, closed.Load())
}

func TestFactorySSEClosesStream(t *testing.T) {
	messages := make(chan []byte, 4)
	closed := make(chan struct{})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sse" {
			defer close(closed)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: endpoint\ndata: /message\n\n")
			w.(http.Flusher).Flush()
			for {
				select {
				case payload := <-messages:
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.WriteHeader(202)
		if req.ID != 0 {
			payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": rpcResult(req.Method)})
			messages <- payload
		}
	}))
	defer endpoint.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := NewFactory().Connect(ctx, dto.MCPServer{Name: "local", Transport: "sse", URL: endpoint.URL + "/sse"})
	require.NoError(t, err)
	tools, err := client.Tools(ctx)
	require.NoError(t, err)
	require.Len(t, tools, 1)
	require.Equal(t, "mcp__local__echo", tools[0].Name())
	require.NoError(t, client.Close())
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("SSE stream was not closed")
	}
}

func TestFactoryInvalidConfigurationAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		cfg     dto.MCPServer
		message string
	}{
		{dto.MCPServer{Transport: "stdio"}, "stdio 传输缺少命令"},
		{dto.MCPServer{Transport: "http"}, "http 传输缺少 URL"},
		{dto.MCPServer{Transport: "sse"}, "sse 传输缺少 URL"},
		{dto.MCPServer{Transport: "other"}, `未知传输方式 "other"`},
	} {
		_, err := NewFactory().Connect(t.Context(), tc.cfg)
		require.EqualError(t, err, tc.message)
	}
	unblock := make(chan struct{})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-unblock:
		}
	}))
	defer endpoint.Close()
	defer close(unblock)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, err := NewFactory().Connect(ctx, dto.MCPServer{Transport: "http", URL: endpoint.URL})
	require.Error(t, err)
}

func TestFactoryStdio(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	args, _ := json.Marshal([]string{"-test.run=^TestStdioHelper$"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := NewFactory().Connect(ctx, dto.MCPServer{Name: "child", Transport: "stdio", Command: executable, Args: args, Env: json.RawMessage(`{"ARTEX_MCP_TEST_HELPER":"1"}`)})
	require.NoError(t, err)
	tools, err := client.Tools(ctx)
	require.NoError(t, err)
	require.Len(t, tools, 1)
	require.Equal(t, "mcp__child__echo", tools[0].Name())
	require.NoError(t, client.Close())
}

func TestStdioHelper(t *testing.T) {
	if os.Getenv("ARTEX_MCP_TEST_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.ID == 0 {
			continue
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": rpcResult(req.Method)})
	}
	os.Exit(0)
}
