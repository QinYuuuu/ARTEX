package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/intercept"
	"github.com/Autumn-27/artex/api/middleware"
	"github.com/stretchr/testify/require"
)

func TestAssetInterceptRoutesAndAuthentication(t *testing.T) {
	mux := http.NewServeMux()
	registerInterceptRoutes(mux, &intercept.Handler{})
	protected := middleware.RequireAuth([]byte("asset-rules-test-key"), mux)
	for _, tc := range []struct{ method, path, pattern string }{
		{"GET", "/api/asset-intercept/rules", "GET /api/asset-intercept/rules"},
		{"POST", "/api/asset-intercept/rules", "POST /api/asset-intercept/rules"},
		{"PUT", "/api/asset-intercept/rules/8", "PUT /api/asset-intercept/rules/{id}"},
		{"DELETE", "/api/asset-intercept/rules/8", "DELETE /api/asset-intercept/rules/{id}"},
		{"POST", "/api/asset-intercept/rules/8/toggle", "POST /api/asset-intercept/rules/{id}/toggle"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		_, pattern := mux.Handler(r)
		require.Equal(t, tc.pattern, pattern)
		w := httptest.NewRecorder()
		protected.ServeHTTP(w, r)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PATCH", tc.path, nil))
		require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	}
}
