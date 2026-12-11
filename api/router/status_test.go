package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/status"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/internal/compat/legacyhttp"
	statuscompat "github.com/Autumn-27/artex/internal/compat/status"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/traffic"
	"github.com/stretchr/testify/require"
)

func TestStatusRoutesAndAuthentication(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = statuscompat.Register(cfg, statuscompat.Bindings{
		ReadyFunc:       func() bool { return false },
		ResolveTaskFunc: func(string) (statuscompat.Task, bool) { return nil, false },
	})
	require.NoError(t, err)
	t.Cleanup(release)
	release, err = trafficcompat.Register(cfg, trafficcompat.Bindings{
		SourceFunc: func() *traffic.Traffic { return nil },
		StateFunc:  func() dto.TrafficState { return dto.TrafficState{} },
	})
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := status.New(cfg, "v1.2.3")
	require.NoError(t, err)
	// Repeated construction must reuse bindings without owning their lifecycle.
	_, err = status.New(cfg, "v1.2.3")
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerStatusRoutes(mux, h)
	key := []byte("status-route-test-key")
	token, err := authbuilder.Sign(key)
	require.NoError(t, err)
	noop := func(http.ResponseWriter, *http.Request) {}
	root := newLegacy(mux, key, legacyhttp.Handlers{SetActive: noop, GetAudit: noop, Gc: noop, GetReport: noop, WebUI: http.NotFoundHandler()})
	for _, tc := range []struct {
		method, path string
		auth         bool
		code         int
		body         string
	}{
		{"GET", "/api/health", false, 200, `{"ok":true,"service":"artex","version":"v1.2.3"}`},
		{"GET", "/api/stats", false, 401, `{"error":"未授权"}`},
		{"GET", "/api/stats", true, 200, `{"engine_mode":"idle","llm_configured":false}`},
		{"GET", "/api/stats?task=active", true, 200, `{"engine_mode":"idle","llm_configured":false}`},
		{"GET", "/api/stats?task=missing", true, 404, `{"error":"task not found"}`},
		{"POST", "/api/health", false, 405, ""},
		{"POST", "/api/stats", true, 405, ""},
	} {
		t.Run(tc.method+tc.path+tc.body, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.auth {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			root.ServeHTTP(w, r)
			require.Equal(t, tc.code, w.Code)
			if tc.body != "" {
				require.JSONEq(t, tc.body, w.Body.String())
			}
		})
	}
}
