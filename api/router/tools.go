package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerToolRoutes(mux *http.ServeMux, h handler.ToolHandler) {
	// 内置工具目录（描述/参数默认值可改、按 agent 绑定；key 与 handler 在代码层）
	mux.HandleFunc("GET /api/tools", h.List)
	mux.HandleFunc("PUT /api/tools/{key}", h.Update)
	mux.HandleFunc("POST /api/tools/custom", h.CreateCustom)
	mux.HandleFunc("POST /api/tools/custom/test", h.TestCustom)
	mux.HandleFunc("PUT /api/tools/custom/{key}", h.UpdateCustom)
	mux.HandleFunc("DELETE /api/tools/custom/{key}", h.DeleteCustom)
	mux.HandleFunc("POST /api/settings/python/detect", h.DetectPython)
	mux.HandleFunc("POST /api/tools/{key}/reset", h.Reset)
}
