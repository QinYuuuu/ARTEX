package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerStatusRoutes(mux *http.ServeMux, h handler.StatusHandler) {
	mux.HandleFunc("GET /api/health", h.Health)
	mux.HandleFunc("GET /api/stats", h.Stats)
	mux.HandleFunc("POST /api/gc", h.GC)
}
