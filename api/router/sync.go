package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerSyncRoutes(mux *http.ServeMux, h handler.AssetSyncHandler) {
	mux.HandleFunc("GET /api/sync/scopesentry/status", h.Status)
	mux.HandleFunc("POST /api/sync/scopesentry/datasource", h.Configure)
	mux.HandleFunc("GET /api/sync/scopesentry/projects", h.Projects)
	mux.HandleFunc("GET /api/sync/scopesentry/tasks", h.Tasks)
	mux.HandleFunc("POST /api/sync/scopesentry/sync", h.Run)
}
