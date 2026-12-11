package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerTaskArchiveRoutes(mux *http.ServeMux, h handler.TaskArchiveHandler) {
	mux.HandleFunc("GET /api/task-archives", h.List)
	mux.HandleFunc("GET /api/task-archives/{id}", h.Get)
	mux.HandleFunc("POST /api/tasks/{id}/archive", h.Queue)
	mux.HandleFunc("POST /api/tasks/archive/batch", h.QueueBatch)
	mux.HandleFunc("POST /api/task-archives/{id}/restore", h.Restore)
	mux.HandleFunc("POST /api/task-archives/restore/batch", h.RestoreBatch)
	mux.HandleFunc("DELETE /api/task-archives/{id}", h.Delete)
	mux.HandleFunc("POST /api/task-archives/delete/batch", h.DeleteBatch)
}
