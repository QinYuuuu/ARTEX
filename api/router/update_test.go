package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/api/handler/update"
	"github.com/Autumn-27/artex/api/middleware"
	"github.com/stretchr/testify/require"
)

func TestUpdateRouteMethodsAndAuthentication(t *testing.T) {
	mux := http.NewServeMux()
	registerUpdateRoutes(mux, &update.Handler{})
	protected := middleware.RequireAuth([]byte("update-route-test-key"), mux)
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/update/check"}, {"POST", "/api/update/apply"},
		{"POST", "/api/update/rollback"}, {"GET", "/api/update/stream"},
	} {
		r := httptest.NewRequest(route.method, route.path, nil)
		_, pattern := mux.Handler(r)
		require.Equal(t, route.method+" "+route.path, pattern)
		w := httptest.NewRecorder()
		protected.ServeHTTP(w, r)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("DELETE", route.path, nil))
		require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	}
}
