package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/logs"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestLogRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	defer release()
	for range 2 {
		h, err := logs.New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		registerLogRoutes(mux, h)
		for _, path := range []string{"/api/logs", "/api/logs/history", "/api/logs/stream"} {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil).WithContext(ctx))
			require.Equal(t, 200, w.Code, path)
			if path == "/api/logs/history" {
				require.JSONEq(t, `{"items":[],"has_more":false}`, w.Body.String())
			}
			if path == "/api/logs/stream" {
				require.True(t, w.Flushed)
				require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
			}
			w = httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
			require.Equal(t, 405, w.Code)
		}
	}
}
