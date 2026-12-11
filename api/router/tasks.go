package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerTaskRoutes(mux *http.ServeMux, h handler.TasksHandler) {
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
