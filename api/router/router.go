// Package router owns HTTP route registration and API/frontend dispatch.
package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler/agents"
	"github.com/Autumn-27/artex/api/handler/asset"
	"github.com/Autumn-27/artex/api/handler/assetsync"
	"github.com/Autumn-27/artex/api/handler/auth"
	"github.com/Autumn-27/artex/api/handler/chat"
	"github.com/Autumn-27/artex/api/handler/company"
	"github.com/Autumn-27/artex/api/handler/conversation"
	"github.com/Autumn-27/artex/api/handler/exploration"
	"github.com/Autumn-27/artex/api/handler/intercept"
	"github.com/Autumn-27/artex/api/handler/llm"
	"github.com/Autumn-27/artex/api/handler/logs"
	"github.com/Autumn-27/artex/api/handler/mcp"
	"github.com/Autumn-27/artex/api/handler/notify"
	"github.com/Autumn-27/artex/api/handler/settings"
	"github.com/Autumn-27/artex/api/handler/siderequest"
	"github.com/Autumn-27/artex/api/handler/skill"
	"github.com/Autumn-27/artex/api/handler/statistics"
	"github.com/Autumn-27/artex/api/handler/status"
	"github.com/Autumn-27/artex/api/handler/taskarchive"
	"github.com/Autumn-27/artex/api/handler/taskcategory"
	"github.com/Autumn-27/artex/api/handler/tasks"
	"github.com/Autumn-27/artex/api/handler/tasktemplate"
	"github.com/Autumn-27/artex/api/handler/tokens"
	"github.com/Autumn-27/artex/api/handler/tool"
	"github.com/Autumn-27/artex/api/handler/traffic"
	"github.com/Autumn-27/artex/api/handler/update"
	"github.com/Autumn-27/artex/api/handler/visibility"
	"github.com/Autumn-27/artex/api/handler/workspace"
	"github.com/Autumn-27/artex/api/middleware"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/compat/legacyhttp"
)

// NewLegacy assembles routes around the handlers still owned by server.
// It does not initialize resources or start background work. As business slices
// migrate, construct their handlers here and remove their legacy adapter fields.
func NewLegacy(cfg *config.Config, workDir string, version string, key []byte, h legacyhttp.Handlers) (http.Handler, error) {
	statusHandler, err := status.New(cfg, version)
	if err != nil {
		return nil, err
	}
	taskHandler, err := tasks.New(cfg)
	if err != nil {
		return nil, err
	}
	archives, err := taskarchive.New(cfg)
	if err != nil {
		return nil, err
	}
	agentHandler, err := agents.New(cfg)
	if err != nil {
		return nil, err
	}
	explorationHandler, err := exploration.New(cfg, workDir)
	if err != nil {
		return nil, err
	}
	authHandler, err := auth.New(cfg, key)
	if err != nil {
		return nil, err
	}
	side, err := siderequest.New(cfg)
	if err != nil {
		return nil, err
	}
	chatHandler, err := chat.New(cfg)
	if err != nil {
		return nil, err
	}
	conversations, err := conversation.New(cfg)
	if err != nil {
		return nil, err
	}
	skills, err := skill.New(cfg)
	if err != nil {
		return nil, err
	}
	tools, err := tool.New(cfg)
	if err != nil {
		return nil, err
	}
	models, err := llm.New(cfg)
	if err != nil {
		return nil, err
	}
	tokenHandler, err := tokens.New(cfg)
	if err != nil {
		return nil, err
	}
	statisticsHandler, err := statistics.New(cfg)
	if err != nil {
		return nil, err
	}
	assets, err := asset.New(cfg)
	if err != nil {
		return nil, err
	}
	settingsHandler, err := settings.New(cfg)
	if err != nil {
		return nil, err
	}
	companies, err := company.New(cfg)
	if err != nil {
		return nil, err
	}
	mcps, err := mcp.New(cfg)
	if err != nil {
		return nil, err
	}
	syncHandler, err := assetsync.New(cfg)
	if err != nil {
		return nil, err
	}
	visibilityHandler, err := visibility.New(cfg)
	if err != nil {
		return nil, err
	}
	notifications, err := notify.New(cfg)
	if err != nil {
		return nil, err
	}
	logHandler, err := logs.New(cfg)
	if err != nil {
		return nil, err
	}
	trafficHandler, err := traffic.New(cfg)
	if err != nil {
		return nil, err
	}
	intercepts, err := intercept.New(cfg)
	if err != nil {
		return nil, err
	}
	updates, err := update.New(cfg, version)
	if err != nil {
		return nil, err
	}
	categories, err := taskcategory.New(cfg)
	if err != nil {
		return nil, err
	}
	templates, err := tasktemplate.New(cfg)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	registerStatusRoutes(mux, statusHandler)
	registerTaskTemplateRoutes(mux, templates)
	registerTaskCategoryRoutes(mux, categories)
	registerTaskRoutes(mux, taskHandler)
	registerTaskArchiveRoutes(mux, archives)
	registerAgentRoutes(mux, agentHandler)
	registerUpdateRoutes(mux, updates)
	registerInterceptRoutes(mux, intercepts)
	registerTrafficRoutes(mux, trafficHandler)
	registerLogRoutes(mux, logHandler)
	registerNotifyRoutes(mux, notifications)
	registerVisibilityRoutes(mux, visibilityHandler)
	registerWorkspaceRoutes(mux, workspace.New(workDir))
	registerAuthRoutes(mux, authHandler)
	registerSyncRoutes(mux, syncHandler)
	registerMCPRoutes(mux, mcps)
	registerCompanyRoutes(mux, companies)
	registerSettingsRoutes(mux, settingsHandler)
	registerAssetRoutes(mux, assets)
	registerSideRoutes(mux, side)
	registerChatRoutes(mux, chatHandler)
	registerConversationRoutes(mux, conversations)
	registerSkillRoutes(mux, skills)
	registerToolRoutes(mux, tools)
	registerLLMRoutes(mux, models)
	registerStatisticsRoutes(mux, statisticsHandler)
	registerTokenRoutes(mux, tokenHandler)
	registerExplorationRoutes(mux, explorationHandler)

	return newLegacy(mux, key, h), nil
}

func newLegacy(mux *http.ServeMux, key []byte, h legacyhttp.Handlers) http.Handler {
	mux.HandleFunc("POST /api/active", h.SetActive)
	mux.HandleFunc("GET /api/audit", h.GetAudit)
	mux.HandleFunc("GET /api/report", h.GetReport)
	mux.HandleFunc("POST /api/gc", h.Gc)

	// /api/* goes through CORS + JWT; everything else is served by the embedded
	// frontend (public — auth is enforced client-side and on the API). With the
	// no-embed build the webui handler just 404s (run `next dev` separately).
	api := middleware.CORS(middleware.RequireAuth(key, mux))
	root := http.NewServeMux()
	root.Handle("/api/", api)
	root.Handle("/", h.WebUI)
	return root
}
