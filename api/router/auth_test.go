package router

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

type authRouteRecorder struct{ method string }

func (h *authRouteRecorder) Status(w http.ResponseWriter, _ *http.Request) { h.method = "status" }
func (h *authRouteRecorder) Init(w http.ResponseWriter, _ *http.Request)   { h.method = "init" }
func (h *authRouteRecorder) Login(w http.ResponseWriter, _ *http.Request)  { h.method = "login" }
func (h *authRouteRecorder) ChangePassword(w http.ResponseWriter, _ *http.Request) {
	h.method = "change-password"
}

func TestAuthRoutes(t *testing.T) {
	h := &authRouteRecorder{}
	mux := http.NewServeMux()
	registerAuthRoutes(mux, h)
	for _, endpoint := range []string{"status", "init", "login", "change-password"} {
		for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
			want := http.MethodPost
			if endpoint == "status" {
				want = http.MethodGet
			}
			h.method = ""
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(method, "/api/auth/"+endpoint, nil))
			if method == want {
				require.Equal(t, 200, w.Code)
				require.Equal(t, endpoint, h.method)
			} else {
				require.Equal(t, 405, w.Code)
				require.Empty(t, h.method)
			}
		}
	}
}
