package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerAssetRoutes(mux *http.ServeMux, h handler.AssetHandler) {
	mux.HandleFunc("GET /api/assets", h.List)
	mux.HandleFunc("GET /api/assets/counts", h.Counts)
	mux.HandleFunc("POST /api/assets", h.Insert)
	mux.HandleFunc("DELETE /api/assets", h.Delete)
}
