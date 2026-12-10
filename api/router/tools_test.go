package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type toolRouteStub struct{}

func toolRouteResponse(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("X-Action", action)
	w.Header().Set("X-Key", r.PathValue("key"))
	w.WriteHeader(204)
}

func (toolRouteStub) List(w http.ResponseWriter, r *http.Request) { toolRouteResponse(w, r, "List") }

func (toolRouteStub) Update(w http.ResponseWriter, r *http.Request) {
	toolRouteResponse(w, r, "Update")
}

func (toolRouteStub) CreateCustom(w http.ResponseWriter, r *http.Request) {
	toolRouteResponse(w, r, "CreateCustom")
}

func (toolRouteStub) TestCustom(w http.ResponseWriter, r *http.Request) {
	toolRouteResponse(w, r, "TestCustom")
}

func (toolRouteStub) UpdateCustom(w http.ResponseWriter, r *http.Request) {
	toolRouteResponse(w, r, "UpdateCustom")
}

func (toolRouteStub) DeleteCustom(w http.ResponseWriter, r *http.Request) {
	toolRouteResponse(w, r, "DeleteCustom")
}

func (toolRouteStub) DetectPython(w http.ResponseWriter, r *http.Request) {
	toolRouteResponse(w, r, "DetectPython")
}

func (toolRouteStub) Reset(w http.ResponseWriter, r *http.Request) { toolRouteResponse(w, r, "Reset") }

func TestToolRoutes(t *testing.T) {
	mux := http.NewServeMux()
	registerToolRoutes(mux, toolRouteStub{})
	for _, tc := range []struct{ method, path, action, key string }{
		{"GET", "/api/tools", "List", ""},
		{"PUT", "/api/tools/demo", "Update", "demo"},
		{"POST", "/api/tools/custom", "CreateCustom", ""},
		{"POST", "/api/tools/custom/test", "TestCustom", ""},
		{"PUT", "/api/tools/custom/demo", "UpdateCustom", "demo"},
		{"DELETE", "/api/tools/custom/demo", "DeleteCustom", "demo"},
		{"POST", "/api/settings/python/detect", "DetectPython", ""},
		{"POST", "/api/tools/demo/reset", "Reset", "demo"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			require.Equal(t, 204, w.Code)
			require.Equal(t, tc.action, w.Header().Get("X-Action"))
			require.Equal(t, tc.key, w.Header().Get("X-Key"))
		})
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/tools/demo", nil))
	require.Equal(t, 405, w.Code)
}
