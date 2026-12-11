package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/tokens"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestTokenRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := tokens.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerTokenRoutes(mux, h)
	for _, tc := range []struct{ path, body string }{
		{"/api/tokens/daily", `[]`},
		{"/api/tokens/conversations", `[]`},
		{"/api/tokens/usage", `{"by_profile":[],"daily":[]}`},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, tc.body, w.Body.String())
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", tc.path, nil))
		require.Equal(t, 405, w.Code)
	}
}
