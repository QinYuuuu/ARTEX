package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type settingsRouteRecorder struct{ method string }

func (h *settingsRouteRecorder) Get(w http.ResponseWriter, _ *http.Request) {
	h.method = "get"
	w.WriteHeader(200)
}
func (h *settingsRouteRecorder) Update(w http.ResponseWriter, _ *http.Request) {
	h.method = "update"
	w.WriteHeader(200)
}

func (h *settingsRouteRecorder) TestWebSearch(w http.ResponseWriter, _ *http.Request) {
	h.method = "test-search"
	w.WriteHeader(200)
}

func TestSettingsRoutes(t *testing.T) {
	h := &settingsRouteRecorder{}
	mux := http.NewServeMux()
	registerSettingsRoutes(mux, h)
	for _, tc := range []struct {
		method, want string
		status       int
	}{
		{"GET", "get", 200}, {"PUT", "update", 200}, {"POST", "", 405}, {"DELETE", "", 405},
	} {
		h.method = ""
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/settings", nil))
		require.Equal(t, tc.status, w.Code)
		require.Equal(t, tc.want, h.method)
	}
	for _, method := range []string{"POST", "GET", "PUT", "DELETE"} {
		h.method = ""
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/settings/web-search/test", nil))
		if method == "POST" {
			require.Equal(t, 200, w.Code)
			require.Equal(t, "test-search", h.method)
		} else {
			require.Equal(t, 405, w.Code)
			require.Empty(t, h.method)
		}
	}
}
