package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerStatisticsRoutes(mux *http.ServeMux, h handler.StatisticsHandler) {
	mux.HandleFunc("GET /api/commands", h.Commands)
	mux.HandleFunc("GET /api/commands/stats", h.Tools)
	mux.HandleFunc("GET /api/tokens/usage", h.Usage)
}
