package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerSettingsRoutes(mux *http.ServeMux, h handler.SettingsHandler) {
	mux.HandleFunc("GET /api/settings", h.Get)
	mux.HandleFunc("PUT /api/settings", h.Update)
	mux.HandleFunc("POST /api/settings/web-search/test", h.TestWebSearch)
}
