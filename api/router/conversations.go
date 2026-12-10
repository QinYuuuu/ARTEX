package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerConversationRoutes(mux *http.ServeMux, h handler.ConversationHandler) {
	mux.HandleFunc("GET /api/conversations", h.List)
	mux.HandleFunc("POST /api/conversations", h.Create)
	mux.HandleFunc("POST /api/conversations/delete/batch", h.DeleteBatch)
	mux.HandleFunc("PATCH /api/conversations/{id}", h.Rename)
	mux.HandleFunc("PATCH /api/conversations/{id}/profile", h.UpdateProfile)
	mux.HandleFunc("DELETE /api/conversations/{id}", h.Delete)
	mux.HandleFunc("GET /api/conversations/{id}/messages", h.Messages)
	mux.HandleFunc("POST /api/conversations/{id}/messages", h.Send)
	mux.HandleFunc("POST /api/conversations/{id}/stop", h.Stop)
	mux.HandleFunc("GET /api/conversations/{id}/messages/{seq}", h.Detail)
}
