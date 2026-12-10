package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestModelsCandidateOrderAndAuthentication(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/anthropic/v1/models":
			require.Equal(t, "key", r.Header.Get("x-api-key"))
			require.Equal(t, "2023-06-01", r.Header.Get("anthropic-version"))
			w.WriteHeader(404)
		case "/models":
			require.Equal(t, "Bearer key", r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/v1/models":
			require.Equal(t, "Bearer key", r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"data":[{"id":"one"},{"id":""},{"id":"two"}]}`))
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	out := New().Models(t.Context(), dto.LLMModelsInput{Provider: "anthropic", BaseURL: srv.URL + "/anthropic/v1/messages", APIKey: "key"})
	require.True(t, out.OK)
	require.NotNil(t, out.Models)
	require.Equal(t, []string{"one", "two"}, *out.Models)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"/anthropic/v1/models", "/models", "/v1/models"}, paths)
}

func TestModelsEmptySuccessAndEndpointNormalization(t *testing.T) {
	for _, format := range []string{"openai", "openai-responses"} {
		t.Run(format, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/v1/models", r.URL.Path)
				_, _ = w.Write([]byte(`{"data":[]}`))
			}))
			defer srv.Close()
			endpoint := "/v1/chat/completions"
			if format == "openai-responses" {
				endpoint = "/v1/responses"
			}
			out := New().Models(t.Context(), dto.LLMModelsInput{Provider: format, BaseURL: srv.URL + endpoint + "/", APIKey: "k"})
			require.True(t, out.OK)
			require.NotNil(t, out.Models)
			require.Empty(t, *out.Models)
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, `{"ok":true,"models":[]}`, string(raw))
		})
	}
}

func TestModelsHTTPErrorAndCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied", http.StatusUnauthorized)
	}))
	defer srv.Close()
	in := dto.LLMModelsInput{Provider: "openai", BaseURL: srv.URL, APIKey: "k"}
	out := New().Models(t.Context(), in)
	require.False(t, out.OK)
	require.Contains(t, out.Error, "API 返回 401: denied")
	require.Nil(t, out.Models)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out = New().Models(ctx, in)
	require.False(t, out.OK)
	require.Contains(t, out.Error, "context canceled")
}

func TestConnectionUsesRequestedModeAndSessionHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/chat/completions", r.URL.Path)
		require.Equal(t, "Bearer key", r.Header.Get("Authorization"))
		require.NotEmpty(t, r.Header.Get("X-Test-Session"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, false, body["stream"])
		require.Equal(t, "high", body["reasoning_effort"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"local","object":"chat.completion","model":"local","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer srv.Close()
	latency, reply, err := New().Test(t.Context(), dto.LLMConfig{Provider: "openai", BaseURL: srv.URL, APIKey: "key", Model: "local", Streaming: false, SessionHeaderKey: "X-Test-Session", ReasoningEffort: "high"})
	require.NoError(t, err)
	require.Equal(t, "OK", reply)
	require.Less(t, latency, 30*time.Second)
}
