package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFrontendIsPublicAndAPIRequiresAuthentication(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/private", func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("unauthenticated request reached API handler")
	})
	root := newRoot(mux, []byte("frontend-route-test-key"))
	w := httptest.NewRecorder()
	root.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Contains(t, []int{http.StatusOK, http.StatusNotFound}, w.Code)
	require.NotContains(t, w.Body.String(), "未授权")
	w = httptest.NewRecorder()
	root.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/private", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
}
