package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerWorkspaceRoutes(mux *http.ServeMux, h handler.WorkspaceHandler) {
	mux.HandleFunc("GET /api/workspace/list", h.List)
	mux.HandleFunc("GET /api/workspace/read", h.Read)
	mux.HandleFunc("POST /api/workspace/write", h.Write)
	mux.HandleFunc("POST /api/workspace/mkdir", h.Mkdir)
	mux.HandleFunc("DELETE /api/workspace/delete", h.Delete)
	mux.HandleFunc("GET /api/workspace/download", h.Download)
	mux.HandleFunc("POST /api/workspace/upload", h.Upload)
}
