package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerSideRoutes(mux *http.ServeMux, h handler.SideRequestHandler) {
	mux.HandleFunc("GET /api/conversations/{id}/side-questions", h.Conversation)
	mux.HandleFunc("POST /api/conversations/{id}/side-questions", h.Conversation)
	mux.HandleFunc("DELETE /api/conversations/{id}/side-questions", h.Conversation)

	registerTaskSideRoutes(mux, h)

	mux.HandleFunc("GET /api/side-questions/{requestID}/events", h.Events)
	mux.HandleFunc("POST /api/side-questions/{requestID}/cancel", h.Cancel)
}

func registerTaskSideRoutes(mux *http.ServeMux, h handler.SideRequestHandler) {
	mux.HandleFunc("GET /api/tasks/{id}/chat/side-questions", h.Main)
	mux.HandleFunc("POST /api/tasks/{id}/chat/side-questions", h.Main)
	mux.HandleFunc("DELETE /api/tasks/{id}/chat/side-questions", h.Main)
	mux.HandleFunc("GET /api/tasks/{id}/intents/{iid}/side-questions", h.Worker)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/side-questions", h.Worker)
	mux.HandleFunc("DELETE /api/tasks/{id}/intents/{iid}/side-questions", h.Worker)
}
