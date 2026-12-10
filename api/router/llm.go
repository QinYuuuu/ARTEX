package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerLLMRoutes(mux *http.ServeMux, h handler.LLMHandler) {
	mux.HandleFunc("GET /api/llm", h.Status)
	mux.HandleFunc("POST /api/llm", h.Configure)
	mux.HandleFunc("POST /api/llm/test", h.Test)
	mux.HandleFunc("GET /api/llm/records", h.Records)
	mux.HandleFunc("DELETE /api/llm/records", h.DeleteRecords)
	mux.HandleFunc("GET /api/llm/records/tasks", h.RecordTasks)
	mux.HandleFunc("GET /api/llm/records/by-model", h.TokenByModel) // 按模型聚合本任务 token 用量
	mux.HandleFunc("GET /api/llm/records/{id}", h.Record)
	mux.HandleFunc("GET /api/llm/profiles", h.Profiles)
	mux.HandleFunc("POST /api/llm/profiles", h.SaveProfile)
	mux.HandleFunc("DELETE /api/llm/profiles/{id}", h.DeleteProfile)
	mux.HandleFunc("POST /api/llm/profiles/active", h.ActivateProfile)
	mux.HandleFunc("GET /api/llm/retry-policy", h.RetryPolicy)
	mux.HandleFunc("POST /api/llm/retry-policy", h.SaveRetryPolicy)
	mux.HandleFunc("GET /api/llm/pool", h.Pool)
	mux.HandleFunc("POST /api/llm/pool/reset", h.ResetPool)
	mux.HandleFunc("POST /api/llm/models", h.Models)
}
