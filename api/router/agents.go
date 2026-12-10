package router

import (
	"github.com/Autumn-27/artex/api/handler"
	"net/http"
)

func registerAgentRoutes(mux *http.ServeMux, h handler.AgentsHandler) {
	mux.HandleFunc("GET /api/agents", h.List)
	mux.HandleFunc("POST /api/agents", h.Create)
	mux.HandleFunc("GET /api/agents/{key}", h.Get)
	mux.HandleFunc("PATCH /api/agents/{key}", h.Update)
	mux.HandleFunc("DELETE /api/agents/{key}", h.Delete)
	mux.HandleFunc("PUT /api/agents/{key}/config", h.SaveConfig)
	mux.HandleFunc("PUT /api/agents/{key}/prompt", h.SavePrompt)
	mux.HandleFunc("POST /api/agents/{key}/prompt/reset", h.ResetPrompt)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup", h.SaveWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/reset", h.ResetWrapup)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup/task-timeout", h.SaveTaskTimeoutWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/task-timeout/reset", h.ResetTaskTimeoutWrapup)
	mux.HandleFunc("GET /api/agents/{key}/triggers", h.ListTriggers)
	mux.HandleFunc("POST /api/agents/{key}/triggers", h.CreateTrigger)
	mux.HandleFunc("PATCH /api/triggers/{id}", h.UpdateTrigger)
	mux.HandleFunc("DELETE /api/triggers/{id}", h.DeleteTrigger)
	mux.HandleFunc("GET /api/agents/{key}/prompts", h.PromptVersions)
	mux.HandleFunc("GET /api/agents/{key}/variables", h.PromptVars)
	mux.HandleFunc("POST /api/agents/{key}/prompt/preview", h.PreviewPrompt)
}
