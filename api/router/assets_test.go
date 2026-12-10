package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/asset"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestAssetRoutesWithoutDatabase(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	// Repeated construction borrows the same published runtime without setup.
	for range 2 {
		h, err := asset.New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		registerAssetRoutes(mux, h)
		for _, tc := range []struct{ method, path string }{
			{"GET", "/api/assets"}, {"GET", "/api/assets/counts"},
			{"POST", "/api/assets"}, {"DELETE", "/api/assets"},
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			require.Equal(t, 503, w.Code)
			require.JSONEq(t, `{"error":"database unavailable"}`, w.Body.String())
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/assets", nil))
		require.Equal(t, 405, w.Code)
	}
}
