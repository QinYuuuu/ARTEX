package websearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProbeLocalDeepSeek(t *testing.T) {
	for _, status := range []int{200, 401} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "POST", r.Method)
				require.Equal(t, "/v1/messages", r.URL.Path)
				require.Equal(t, "test-key", r.Header.Get("x-api-key"))
				var body struct {
					Model    string `json:"model"`
					Stream   bool   `json:"stream"`
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				require.Equal(t, "test-model", body.Model)
				require.True(t, body.Stream)
				require.Len(t, body.Messages, 1)
				require.Contains(t, body.Messages[0].Content, "test query")
				if status != 200 {
					http.Error(w, "denied", status)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"web_search_tool_result\",\"content\":[{\"type\":\"web_search_result\",\"title\":\"Example\",\"url\":\"https://example.com\"}]}}\n\n")
			}))
			defer upstream.Close()
			count, err := New().Probe(t.Context(), Config{Backend: "deepseek", DeepSeekBaseURL: upstream.URL, DeepSeekAPIKey: "test-key", DeepSeekModel: "test-model"}, "test query", 3)
			if status == 200 {
				require.NoError(t, err)
				require.Equal(t, 1, count)
			} else {
				require.ErrorContains(t, err, "HTTP 401")
				require.Zero(t, count)
			}
		})
	}
}

func TestProbeCanceledRequest(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("canceled probe reached the upstream")
	}))
	defer upstream.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := New().Probe(ctx, Config{Backend: "deepseek", DeepSeekBaseURL: upstream.URL, DeepSeekAPIKey: "test-key", DeepSeekModel: "test-model"}, "test", 3)
	require.ErrorIs(t, err, context.Canceled)
}
