package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler/update"
)

// All update endpoints retain the router's default JWT authentication.
func registerUpdateRoutes(mux *http.ServeMux, h *update.Handler) {
	mux.HandleFunc("GET /api/update/check", h.Check)
	mux.HandleFunc("POST /api/update/apply", h.Apply)
	mux.HandleFunc("POST /api/update/rollback", h.Rollback)
	mux.HandleFunc("GET /api/update/stream", h.Stream)
}
