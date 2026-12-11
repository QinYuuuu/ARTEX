package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler/intercept"
)

func registerInterceptRoutes(mux *http.ServeMux, h *intercept.Handler) {
	mux.HandleFunc("GET /api/intercept/rules", h.ListRules)
	mux.HandleFunc("POST /api/intercept/rules", h.CreateRule)
	mux.HandleFunc("PUT /api/intercept/rules/{id}", h.UpdateRule)
	mux.HandleFunc("DELETE /api/intercept/rules/{id}", h.DeleteRule)
	mux.HandleFunc("POST /api/intercept/rules/{id}/toggle", h.ToggleRule)
	mux.HandleFunc("GET /api/intercept/pending", h.ListPending)
	mux.HandleFunc("GET /api/intercept/pending/{id}", h.GetOne)
	mux.HandleFunc("POST /api/intercept/pending/{id}/decide", h.Decide)
	mux.HandleFunc("GET /api/intercept/history", h.History)
	mux.HandleFunc("GET /api/intercept/history/{id}", h.Detail)
	mux.HandleFunc("GET /api/intercept/history/{id}/execution", h.Execution)
	mux.HandleFunc("GET /api/intercept/task/{taskID}", h.ListTaskItems)
	mux.HandleFunc("GET /api/intercept/tool-config", h.GetToolConfig)
	mux.HandleFunc("PUT /api/intercept/tool-config", h.SetToolConfig)
	mux.HandleFunc("GET /api/intercept/judge", h.GetJudgeConfig)
	mux.HandleFunc("PUT /api/intercept/judge", h.SetJudgeConfig)
	mux.HandleFunc("GET /api/intercept/judge/usage", h.JudgeUsage) // 兜底审批累计 token 用量

	mux.HandleFunc("GET /api/asset-intercept/rules", h.ListAssetRules)
	mux.HandleFunc("POST /api/asset-intercept/rules", h.CreateAssetRule)
	mux.HandleFunc("PUT /api/asset-intercept/rules/{id}", h.UpdateAssetRule)
	mux.HandleFunc("DELETE /api/asset-intercept/rules/{id}", h.DeleteAssetRule)
	mux.HandleFunc("POST /api/asset-intercept/rules/{id}/toggle", h.ToggleAssetRule)
	mux.HandleFunc("GET /api/tasks/{id}/intercept-rules", h.TaskListRules)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules", h.TaskCreateRule)
	mux.HandleFunc("PUT /api/tasks/{id}/intercept-rules/{rid}", h.TaskUpdateRule)
	mux.HandleFunc("DELETE /api/tasks/{id}/intercept-rules/{rid}", h.TaskDeleteRule)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules/{rid}/toggle", h.TaskToggleRule)
}
