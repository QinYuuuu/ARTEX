package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler/logs"
)

func registerLogRoutes(mux *http.ServeMux, h *logs.Handler) {
	mux.HandleFunc("GET /api/logs", h.Recent)
	mux.HandleFunc("GET /api/logs/history", h.History)
	mux.HandleFunc("GET /api/logs/stream", h.Stream)
}
