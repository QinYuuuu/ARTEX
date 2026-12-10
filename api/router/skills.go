package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler"
)

func registerSkillRoutes(mux *http.ServeMux, h handler.SkillHandler) {
	// Skill CRUD (文件系统)
	mux.HandleFunc("GET /api/skills/git-source", h.GitStatus)
	mux.HandleFunc("POST /api/skills/git-source/sync", h.GitSync)
	mux.HandleFunc("GET /api/skills", h.List)
	mux.HandleFunc("POST /api/skills", h.Create)
	mux.HandleFunc("POST /api/skills/upload", h.Upload)
	mux.HandleFunc("DELETE /api/skills/{name}", h.Delete)
	mux.HandleFunc("GET /api/skills/missing", h.Missing)    // 未命中(想调但不存在)的 skill 名
	mux.HandleFunc("GET /api/skills/{name}/usage", h.Usage) // 单个 skill 的最近调用
	mux.HandleFunc("PUT /api/skills/{name}/meta", h.UpdateMeta)
	mux.HandleFunc("POST /api/skills/{name}/dirs", h.CreateDir)
	mux.HandleFunc("GET /api/skills/{name}/files", h.ListFiles)
	// {file...} captures path segments including slashes (e.g. scripts/extract.py)
	mux.HandleFunc("GET /api/skills/{name}/files/{file...}", h.ReadFile)
	mux.HandleFunc("PUT /api/skills/{name}/files/{file...}", h.WriteFile)
	mux.HandleFunc("DELETE /api/skills/{name}/files/{file...}", h.DeletePath)
}
