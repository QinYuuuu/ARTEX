package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type chatRouteStub struct{}

func chatRouteResponse(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("X-Action", action)
	w.Header().Set("X-Task", r.PathValue("id"))
	w.Header().Set("X-Query", r.URL.RawQuery)
	w.WriteHeader(http.StatusNoContent)
}
func (chatRouteStub) SearchMentions(w http.ResponseWriter, r *http.Request) {
	chatRouteResponse(w, r, "mentions")
}
func (chatRouteStub) Send(w http.ResponseWriter, r *http.Request) { chatRouteResponse(w, r, "send") }
func (chatRouteStub) Upload(w http.ResponseWriter, r *http.Request) {
	chatRouteResponse(w, r, "upload")
}
func (chatRouteStub) Status(w http.ResponseWriter, r *http.Request) {
	chatRouteResponse(w, r, "status")
}
func (chatRouteStub) Stop(w http.ResponseWriter, r *http.Request) { chatRouteResponse(w, r, "stop") }

func TestChatRoutes(t *testing.T) {
	mux := http.NewServeMux()
	registerChatRoutes(mux, chatRouteStub{})
	for _, tt := range []struct{ method, path, action, task, query string }{
		{"GET", "/api/chat/mentions?kind=asset&q=example", "mentions", "", "kind=asset&q=example"},
		{"POST", "/api/chat?task=7", "send", "", "task=7"},
		{"POST", "/api/chat/upload?scope=task&id=7", "upload", "", "scope=task&id=7"},
		{"GET", "/api/tasks/007/chat/status", "status", "007", ""},
		{"POST", "/api/tasks/7/chat/stop", "stop", "7", ""},
	} {
		t.Run(tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
			require.Equal(t, 204, w.Code)
			require.Equal(t, tt.action, w.Header().Get("X-Action"))
			require.Equal(t, tt.task, w.Header().Get("X-Task"))
			require.Equal(t, tt.query, w.Header().Get("X-Query"))
		})
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/chat", nil))
	require.Equal(t, 405, w.Code)
}
