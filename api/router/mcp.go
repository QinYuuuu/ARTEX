package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerMCPRoutes(mux *http.ServeMux, h handler.MCPHandler) {
	mux.HandleFunc("GET /api/mcp", h.List)
	mux.HandleFunc("POST /api/mcp", h.Save)
	mux.HandleFunc("DELETE /api/mcp/{id}", h.Delete)
	mux.HandleFunc("GET /api/mcp/{id}/tools", h.Tools)
	mux.HandleFunc("POST /api/mcp/{id}/refresh", h.Refresh)
}
