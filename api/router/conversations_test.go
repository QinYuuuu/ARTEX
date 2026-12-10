package router

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

type conversationRouteStub struct{}

func conversationRouteResponse(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("X-Action", action)
	w.Header().Set("X-ID", r.PathValue("id"))
	w.Header().Set("X-Seq", r.PathValue("seq"))
	w.WriteHeader(204)
}
func (conversationRouteStub) List(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "List")
}
func (conversationRouteStub) Create(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "Create")
}
func (conversationRouteStub) DeleteBatch(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "DeleteBatch")
}
func (conversationRouteStub) Rename(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "Rename")
}
func (conversationRouteStub) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "UpdateProfile")
}
func (conversationRouteStub) Delete(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "Delete")
}
func (conversationRouteStub) Messages(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "Messages")
}
func (conversationRouteStub) Send(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "Send")
}
func (conversationRouteStub) Stop(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "Stop")
}
func (conversationRouteStub) Detail(w http.ResponseWriter, r *http.Request) {
	conversationRouteResponse(w, r, "Detail")
}
func TestConversationRoutes(t *testing.T) {
	mux := http.NewServeMux()
	registerConversationRoutes(mux, conversationRouteStub{})
	for _, tt := range []struct{ method, path, action, id, seq string }{
		{"GET", "/api/conversations", "List", "", ""},
		{"POST", "/api/conversations", "Create", "", ""},
		{"POST", "/api/conversations/delete/batch", "DeleteBatch", "", ""},
		{"PATCH", "/api/conversations/007", "Rename", "007", ""},
		{"PATCH", "/api/conversations/007/profile", "UpdateProfile", "007", ""},
		{"DELETE", "/api/conversations/007", "Delete", "007", ""},
		{"GET", "/api/conversations/007/messages", "Messages", "007", ""},
		{"POST", "/api/conversations/007/messages", "Send", "007", ""},
		{"POST", "/api/conversations/007/stop", "Stop", "007", ""},
		{"GET", "/api/conversations/007/messages/12", "Detail", "007", "12"},
	} {
		t.Run(tt.action, func(t *testing.T) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, nil))
			require.Equal(t, 204, w.Code)
			require.Equal(t, tt.action, w.Header().Get("X-Action"))
			require.Equal(t, tt.id, w.Header().Get("X-ID"))
			require.Equal(t, tt.seq, w.Header().Get("X-Seq"))
		})
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/conversations/7", nil))
	require.Equal(t, 405, w.Code)
}
