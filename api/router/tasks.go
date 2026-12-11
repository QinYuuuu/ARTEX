package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
	"github.com/Autumn-27/artex/api/handler/intercept"
)

func registerTaskRoutes(mux *http.ServeMux, h handler.TasksHandler) {
	mux.HandleFunc("POST /api/active", h.SetActive)
	mux.HandleFunc("GET /api/report", h.GetReport)
	mux.HandleFunc("GET /api/audit", h.GetAudit)
	mux.HandleFunc("GET /api/tasks", h.List)
	mux.HandleFunc("POST /api/tasks", h.Create)
	mux.HandleFunc("POST /api/tasks/category/batch", h.UpdateCategoryBatch)
	mux.HandleFunc("GET /api/tasks/{id}", h.Get)
	mux.HandleFunc("PATCH /api/tasks/{id}", h.UpdateMetadata)
	mux.HandleFunc("PATCH /api/tasks/{id}/category", h.UpdateCategory)
	mux.HandleFunc("POST /api/tasks/control/batch", h.ControlBatch)
	mux.HandleFunc("POST /api/tasks/{id}/control", h.Control)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/control", h.ControlIntent)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/messages", h.SendWorkerMessage)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/rerun", h.RerunIntent)
	mux.HandleFunc("POST /api/tasks/{id}/intents/rerun-blocked", h.RerunBlocked)
	mux.HandleFunc("GET /api/tasks/{id}/coverage", h.Coverage)
	mux.HandleFunc("GET /api/tasks/{id}/coverage-graph", h.CoverageGraph)
	mux.HandleFunc("GET /api/tasks/{id}/asset-refs", h.AssetRefs)
	mux.HandleFunc("GET /api/tasks/{id}/intent-assets", h.IntentAssets)
	mux.HandleFunc("POST /api/tasks/{id}/assets", h.AttachAssets)
	mux.HandleFunc("DELETE /api/tasks/{id}/assets/{assetID}", h.DetachAsset)
	mux.HandleFunc("GET /api/tasks/{id}/scope", h.ListScope)
	mux.HandleFunc("POST /api/tasks/{id}/scope", h.AddScope)
	mux.HandleFunc("DELETE /api/tasks/{id}/scope/{sid}", h.DeleteScope)
	mux.HandleFunc("GET /api/tasks/{id}/goals", h.ListGoals)
	mux.HandleFunc("POST /api/tasks/{id}/goals", h.AddGoal)
	mux.HandleFunc("PATCH /api/tasks/{id}/goals/{gid}", h.EditGoal)
	mux.HandleFunc("DELETE /api/tasks/{id}/goals/{gid}", h.DeleteGoal)
	mux.HandleFunc("GET /api/tasks/{id}/constraints", h.ListConstraints)
	mux.HandleFunc("POST /api/tasks/{id}/constraints", h.AddConstraint)
	mux.HandleFunc("PATCH /api/tasks/{id}/constraints/{cid}", h.EditConstraint)
	mux.HandleFunc("DELETE /api/tasks/{id}/constraints/{cid}", h.DeleteConstraint)
	mux.HandleFunc("PUT /api/tasks/{id}/llm", h.UpdateLLM)
	mux.HandleFunc("GET /api/tasks/{id}/llm/resolution", h.LLMResolution)
	mux.HandleFunc("DELETE /api/tasks/{id}", h.Delete)
}

func registerTaskCategoryRoutes(mux *http.ServeMux, h handler.TaskCategoryHandler) {
	mux.HandleFunc("GET /api/task-categories", h.List)
	mux.HandleFunc("POST /api/task-categories", h.Create)
	mux.HandleFunc("PATCH /api/task-categories/{id}", h.Rename)
	mux.HandleFunc("DELETE /api/task-categories/{id}", h.Delete)
}

func registerTaskTemplateRoutes(mux *http.ServeMux, h handler.TaskTemplateHandler) {
	mux.HandleFunc("GET /api/task-templates", h.List)
	mux.HandleFunc("POST /api/task-templates", h.Create)
	mux.HandleFunc("PATCH /api/task-templates/{id}", h.Update)
	mux.HandleFunc("DELETE /api/task-templates/{id}", h.Delete)
}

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

func registerTaskChatRoutes(mux *http.ServeMux, h handler.ChatHandler) {
	mux.HandleFunc("GET /api/tasks/{id}/chat/status", h.Status)
	mux.HandleFunc("POST /api/tasks/{id}/chat/stop", h.Stop)
}

func registerTaskInterceptRoutes(mux *http.ServeMux, h *intercept.Handler) {
	mux.HandleFunc("GET /api/intercept/task/{taskID}", h.ListTaskItems)
	mux.HandleFunc("GET /api/tasks/{id}/intercept-rules", h.TaskListRules)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules", h.TaskCreateRule)
	mux.HandleFunc("PUT /api/tasks/{id}/intercept-rules/{rid}", h.TaskUpdateRule)
	mux.HandleFunc("DELETE /api/tasks/{id}/intercept-rules/{rid}", h.TaskDeleteRule)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules/{rid}/toggle", h.TaskToggleRule)
}
