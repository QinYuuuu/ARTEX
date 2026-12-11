package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerTokenRoutes(mux *http.ServeMux, h handler.TokensHandler) {
	mux.HandleFunc("GET /api/tokens/daily", h.Daily)
	mux.HandleFunc("GET /api/tokens/conversations", h.Conversations)
	mux.HandleFunc("GET /api/tokens/usage", h.Usage)
}
