package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerVisibilityRoutes(mux *http.ServeMux, h handler.VisibilityHandler) {
	mux.HandleFunc("GET /api/agents/{key}/visibility", h.Agent)
	mux.HandleFunc("PUT /api/agents/{key}/visibility", h.SetAgent)
	mux.HandleFunc("GET /api/visibility/mcp/{id}", h.MCP)
	mux.HandleFunc("POST /api/visibility/mcp/toggle", h.SetMCP)
	mux.HandleFunc("GET /api/visibility/skill/{name}", h.Skill)
	mux.HandleFunc("POST /api/visibility/skill/toggle", h.SetSkill)
}
