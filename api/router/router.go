// Package router owns HTTP route registration and API/frontend dispatch.
package router

import (
	"net/http"

	"github.com/Autumn-27/artex/api/handler/siderequest"
	"github.com/Autumn-27/artex/api/middleware"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/compat/legacyhttp"
)

// NewLegacy assembles routes around the handlers still owned by server.
// It does not initialize resources or start background work. As business slices
// migrate, construct their handlers here and remove their legacy adapter fields.
func NewLegacy(cfg *config.Config, h legacyhttp.Handlers) (http.Handler, error) {
	side, err := siderequest.New(cfg)
	if err != nil {
		return nil, err
	}
	return newLegacy(h, side), nil
}

func newLegacy(h legacyhttp.Handlers, side sideRequestHandler) http.Handler {
	mux := http.NewServeMux()
	registerSideRoutes(mux, side)

	// Auth routes — exempt from JWT check (handled in requireAuth)
	mux.HandleFunc("GET /api/auth/status", h.AuthStatus)
	mux.HandleFunc("POST /api/auth/init", h.AuthInit)
	mux.HandleFunc("POST /api/auth/login", h.AuthLogin)
	mux.HandleFunc("POST /api/auth/change-password", h.AuthChangePassword)

	mux.HandleFunc("GET /api/health", h.Health)
	mux.HandleFunc("GET /api/stats", h.Stats)
	mux.HandleFunc("GET /api/logs", h.GetLogs)
	mux.HandleFunc("GET /api/logs/history", h.GetLogsHistory)
	mux.HandleFunc("GET /api/logs/stream", h.StreamLogs)

	// 页面一键更新。走的是默认的 JWT 鉴权（auth.go 只放行 /api/auth/* 和
	// /api/health），所以这几个改动程序自身的接口天然需要登录。
	mux.HandleFunc("GET /api/update/check", h.UpdateCheck)
	mux.HandleFunc("POST /api/update/apply", h.UpdateApply)
	mux.HandleFunc("POST /api/update/rollback", h.UpdateRollback)
	mux.HandleFunc("GET /api/update/stream", h.UpdateStream)

	mux.HandleFunc("GET /api/tasks", h.ListTasks)
	mux.HandleFunc("POST /api/tasks", h.CreateTask)
	mux.HandleFunc("GET /api/task-categories", h.PgListTaskCategories)
	mux.HandleFunc("POST /api/task-categories", h.PgCreateTaskCategory)
	mux.HandleFunc("PATCH /api/task-categories/{id}", h.PgRenameTaskCategory)
	mux.HandleFunc("DELETE /api/task-categories/{id}", h.PgDeleteTaskCategory)
	mux.HandleFunc("POST /api/tasks/category/batch", h.UpdateTasksCategoryBatch)
	mux.HandleFunc("GET /api/task-templates", h.PgListTaskTemplates)
	mux.HandleFunc("POST /api/task-templates", h.PgCreateTaskTemplate)
	mux.HandleFunc("PATCH /api/task-templates/{id}", h.PgUpdateTaskTemplate)
	mux.HandleFunc("DELETE /api/task-templates/{id}", h.PgDeleteTaskTemplate)
	mux.HandleFunc("GET /api/tasks/{id}", h.GetTask)
	mux.HandleFunc("PATCH /api/tasks/{id}", h.UpdateTaskMetadata)
	mux.HandleFunc("PATCH /api/tasks/{id}/category", h.UpdateTaskCategory)
	// 任务级资产拦截/允许规则
	mux.HandleFunc("GET /api/tasks/{id}/intercept-rules", h.TaskInterceptListRules)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules", h.TaskInterceptCreateRule)
	mux.HandleFunc("PUT /api/tasks/{id}/intercept-rules/{rid}", h.TaskInterceptUpdateRule)
	mux.HandleFunc("DELETE /api/tasks/{id}/intercept-rules/{rid}", h.TaskInterceptDeleteRule)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules/{rid}/toggle", h.TaskInterceptToggleRule)
	mux.HandleFunc("POST /api/tasks/control/batch", h.ControlTasksBatch)
	mux.HandleFunc("GET /api/task-archives", h.ListTaskArchives)
	mux.HandleFunc("GET /api/task-archives/{id}", h.GetTaskArchive)
	mux.HandleFunc("POST /api/tasks/{id}/archive", h.QueueTaskArchive)
	mux.HandleFunc("POST /api/tasks/archive/batch", h.QueueTaskArchivesBatch)
	mux.HandleFunc("POST /api/task-archives/{id}/restore", h.QueueTaskArchiveRestore)
	mux.HandleFunc("POST /api/task-archives/restore/batch", h.RestoreTaskArchivesBatch)
	mux.HandleFunc("DELETE /api/task-archives/{id}", h.QueueTaskArchiveDelete)
	mux.HandleFunc("POST /api/task-archives/delete/batch", h.DeleteTaskArchivesBatch)
	mux.HandleFunc("GET /api/tasks/{id}/coverage", h.TaskCoverage)
	mux.HandleFunc("GET /api/tasks/{id}/coverage-graph", h.TaskCoverageGraph)
	mux.HandleFunc("GET /api/tasks/{id}/asset-refs", h.TaskAssetRefs)
	mux.HandleFunc("POST /api/tasks/{id}/assets", h.AttachTaskAssets)
	mux.HandleFunc("DELETE /api/tasks/{id}/assets/{assetID}", h.DetachTaskAsset)
	mux.HandleFunc("GET /api/tasks/{id}/intent-assets", h.TaskIntentAssets)

	// 工作空间文件管理器（针对 workDir）
	mux.HandleFunc("GET /api/workspace/list", h.WsList)
	mux.HandleFunc("GET /api/workspace/read", h.WsRead)
	mux.HandleFunc("POST /api/workspace/write", h.WsWrite)
	mux.HandleFunc("POST /api/workspace/mkdir", h.WsMkdir)
	mux.HandleFunc("DELETE /api/workspace/delete", h.WsDelete)
	mux.HandleFunc("GET /api/workspace/download", h.WsDownload)
	mux.HandleFunc("POST /api/workspace/upload", h.WsUpload)
	mux.HandleFunc("GET /api/tasks/{id}/scope", h.TaskScopeList)
	mux.HandleFunc("POST /api/tasks/{id}/scope", h.TaskScopeAdd)
	mux.HandleFunc("DELETE /api/tasks/{id}/scope/{sid}", h.TaskScopeDelete)
	mux.HandleFunc("GET /api/tasks/{id}/goals", h.ListGoals)                       // 目标管理:列出本任务全部目标
	mux.HandleFunc("POST /api/tasks/{id}/goals", h.AddGoal)                        // 目标管理:人工新增目标(复活任务)
	mux.HandleFunc("PATCH /api/tasks/{id}/goals/{gid}", h.EditGoal)                // 目标管理:修改目标(复活任务)
	mux.HandleFunc("DELETE /api/tasks/{id}/goals/{gid}", h.DeleteGoal)             // 目标管理:硬删除目标(不复活)
	mux.HandleFunc("GET /api/tasks/{id}/constraints", h.ListConstraints)           // 约束管理:列出本任务操作约束
	mux.HandleFunc("POST /api/tasks/{id}/constraints", h.AddConstraint)            // 约束管理:新增约束(不通知 planner)
	mux.HandleFunc("PATCH /api/tasks/{id}/constraints/{cid}", h.EditConstraint)    // 约束管理:修改约束
	mux.HandleFunc("DELETE /api/tasks/{id}/constraints/{cid}", h.DeleteConstraint) // 约束管理:删除约束
	mux.HandleFunc("POST /api/tasks/{id}/control", h.Control)
	mux.HandleFunc("PUT /api/tasks/{id}/llm", h.UpdateTaskLLMProfiles)
	mux.HandleFunc("GET /api/tasks/{id}/llm/resolution", h.TaskLLMResolutionHandler)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/control", h.ControlIntent)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/messages", h.SendWorkerMessage)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/rerun", h.RerunIntent)    // 重跑单条 blocked/exhausted/stopped 意图
	mux.HandleFunc("POST /api/tasks/{id}/intents/rerun-blocked", h.RerunBlocked) // 批量重跑本任务全部 blocked 意图
	mux.HandleFunc("POST /api/active", h.SetActive)

	mux.HandleFunc("GET /api/llm", h.GetLLM)
	mux.HandleFunc("POST /api/llm", h.SetLLM)
	mux.HandleFunc("POST /api/llm/test", h.TestLLM)

	// asset system
	mux.HandleFunc("GET /api/assets", h.ListAssets)
	mux.HandleFunc("GET /api/assets/counts", h.AssetCounts)
	mux.HandleFunc("POST /api/assets", h.InsertAssets)
	mux.HandleFunc("DELETE /api/assets", h.DeleteAssets)

	// company system
	mux.HandleFunc("GET /api/companies", h.ListCompanies)
	mux.HandleFunc("POST /api/companies", h.CreateCompany)
	mux.HandleFunc("GET /api/companies/{id}", h.GetCompany)
	mux.HandleFunc("DELETE /api/companies/{id}", h.DeleteCompany)
	mux.HandleFunc("POST /api/companies/{id}/scope", h.AddCompanyScope)
	mux.HandleFunc("POST /api/companies/reattribute", h.Reattribute)

	mux.HandleFunc("GET /api/exploration/frontier", h.Frontier)
	mux.HandleFunc("GET /api/exploration/findings", h.Findings)
	mux.HandleFunc("GET /api/exploration/findings/groups", h.FindingGroups)
	mux.HandleFunc("GET /api/exploration/findings/asset-tree", h.FindingAssetTree)
	mux.HandleFunc("GET /api/exploration/findings/stats", h.FindingStats)
	mux.HandleFunc("GET /api/exploration/findings/export", h.FindingsExport)
	registerFindingTraffic(mux, h)
	mux.HandleFunc("GET /api/exploration/findings/{id}", h.GetFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/lineage", h.FindingLineage)
	mux.HandleFunc("POST /api/exploration/findings/{id}/deepen", h.DeepenFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/retests", h.ListFindingRetests)
	mux.HandleFunc("GET /api/exploration/findings/retests/active", h.ListActiveFindingRetests)
	mux.HandleFunc("POST /api/exploration/findings/{id}/retests", h.StartFindingRetest)
	mux.HandleFunc("PATCH /api/exploration/findings/{id}", h.PatchFinding)
	mux.HandleFunc("DELETE /api/exploration/findings/{id}", h.DeleteFinding)
	mux.HandleFunc("GET /api/exploration/intents", h.Intents)
	mux.HandleFunc("GET /api/exploration/graph", h.ExplorationGraph)
	mux.HandleFunc("GET /api/exploration/nodes", h.ExplorationNodes)
	mux.HandleFunc("GET /api/exploration/activity", h.Activity)
	mux.HandleFunc("GET /api/exploration/activity/history", h.ActivityHistory)
	mux.HandleFunc("GET /api/exploration/main-sessions", h.MainSessions)
	mux.HandleFunc("POST /api/exploration/main-session/new", h.NewMainSession)
	mux.HandleFunc("GET /api/exploration/activity/stream", h.StreamActivity)
	mux.HandleFunc("GET /api/exploration/activity/{seq}", h.ActivityDetail)
	mux.HandleFunc("GET /api/exploration/tokens", h.TokenStats)
	mux.HandleFunc("GET /api/tokens/daily", h.TokenDailyStats)
	mux.HandleFunc("GET /api/tokens/conversations", h.ConversationTokens)
	mux.HandleFunc("GET /api/tokens/usage", h.PgUsageStats) // 全局 llm_usage 聚合（仪表盘新版视图）

	mux.HandleFunc("GET /api/audit", h.GetAudit)
	mux.HandleFunc("POST /api/gc", h.Gc)
	mux.HandleFunc("GET /api/traffic", h.GetTraffic)
	mux.HandleFunc("GET /api/traffic/hosts", h.GetTrafficHosts)
	mux.HandleFunc("DELETE /api/traffic", h.DeleteTraffic)
	mux.HandleFunc("DELETE /api/traffic/hosts", h.DeleteTrafficHosts)
	mux.HandleFunc("DELETE /api/traffic/all", h.DeleteAllTraffic)
	mux.HandleFunc("GET /api/traffic/exchange", h.GetTrafficExchange)
	mux.HandleFunc("GET /api/traffic/blob", h.GetTrafficBlob)
	mux.HandleFunc("GET /api/commands", h.PgListCommands)
	mux.HandleFunc("GET /api/commands/stats", h.PgToolStats) // 按工具聚合调用次数
	mux.HandleFunc("GET /api/llm/records", h.PgListLLMRecords)
	mux.HandleFunc("DELETE /api/llm/records", h.PgDeleteLLMRecords)
	mux.HandleFunc("GET /api/llm/records/tasks", h.PgLLMTasks)
	mux.HandleFunc("GET /api/llm/records/by-model", h.PgTokenByModel) // 按模型聚合本任务 token 用量
	mux.HandleFunc("GET /api/llm/records/{id}", h.PgGetLLMRecord)
	mux.HandleFunc("GET /api/settings", h.GetSettings)
	mux.HandleFunc("PUT /api/settings", h.PutSettings)
	// 漏洞 IM 推送。渠道是「多实例 + 各自过滤规则」的资源，因此独立成一组
	// REST 接口，而不是塞进扁平的 /api/settings 键值里。
	mux.HandleFunc("GET /api/notify/meta", h.NotifyMeta)
	mux.HandleFunc("GET /api/notify/channels", h.NotifyListChannels)
	mux.HandleFunc("POST /api/notify/channels", h.NotifyCreateChannel)
	mux.HandleFunc("PATCH /api/notify/channels/{id}", h.NotifyUpdateChannel)
	mux.HandleFunc("DELETE /api/notify/channels/{id}", h.NotifyDeleteChannel)
	mux.HandleFunc("POST /api/notify/channels/{id}/test", h.NotifyTestChannel)
	mux.HandleFunc("GET /api/notify/deliveries", h.NotifyListDeliveries)
	mux.HandleFunc("POST /api/notify/deliveries/{id}/retry", h.NotifyRetryDelivery)
	mux.HandleFunc("POST /api/settings/web-search/test", h.TestWebSearch)
	mux.HandleFunc("GET /api/report", h.GetReport)
	mux.HandleFunc("GET /api/chat/mentions", h.SearchChatMentions)
	mux.HandleFunc("POST /api/chat", h.Chat)
	mux.HandleFunc("POST /api/chat/upload", h.ChatUpload) // 方式1 文件上传:落到会话/任务工作目录 uploads/
	mux.HandleFunc("GET /api/tasks/{id}/chat/status", h.TaskChatStatus)
	mux.HandleFunc("POST /api/tasks/{id}/chat/stop", h.StopChat)

	// --- 管理后台 API (PostgreSQL 数据源; 新版数据库与管理后台方案) ---
	mux.HandleFunc("DELETE /api/tasks/{id}", h.PgDeleteTask)
	// Agents
	// conversations (chat page)
	mux.HandleFunc("GET /api/conversations", h.PgListConversations)
	mux.HandleFunc("POST /api/conversations", h.PgCreateConversation)
	mux.HandleFunc("POST /api/conversations/delete/batch", h.PgDeleteConversationsBatch)
	mux.HandleFunc("PATCH /api/conversations/{id}", h.PgRenameConversation)
	mux.HandleFunc("PATCH /api/conversations/{id}/profile", h.PgUpdateConversation)
	mux.HandleFunc("DELETE /api/conversations/{id}", h.PgDeleteConversation)
	mux.HandleFunc("GET /api/conversations/{id}/messages", h.PgConversationMessages)
	mux.HandleFunc("POST /api/conversations/{id}/messages", h.PgSendConversationMessage)
	mux.HandleFunc("POST /api/conversations/{id}/stop", h.PgStopConversation)
	mux.HandleFunc("GET /api/conversations/{id}/messages/{seq}", h.PgConversationMsgDetail)

	mux.HandleFunc("GET /api/agents", h.PgListAgents)
	mux.HandleFunc("POST /api/agents", h.PgCreateAgent)
	mux.HandleFunc("GET /api/agents/{key}", h.PgGetAgent)
	mux.HandleFunc("PATCH /api/agents/{key}", h.PgUpdateAgent)
	mux.HandleFunc("DELETE /api/agents/{key}", h.PgDeleteAgent)
	mux.HandleFunc("PUT /api/agents/{key}/config", h.PgSaveAgentConfig)
	mux.HandleFunc("PUT /api/agents/{key}/prompt", h.PgSavePrompt)
	mux.HandleFunc("POST /api/agents/{key}/prompt/reset", h.PgResetPrompt)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup", h.PgSaveWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/reset", h.PgResetWrapup)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup/task-timeout", h.PgSaveTaskTimeoutWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/task-timeout/reset", h.PgResetTaskTimeoutWrapup)
	mux.HandleFunc("GET /api/agents/{key}/triggers", h.PgListTriggers)
	mux.HandleFunc("POST /api/agents/{key}/triggers", h.PgCreateTrigger)
	mux.HandleFunc("PATCH /api/triggers/{id}", h.PgUpdateTrigger)
	mux.HandleFunc("DELETE /api/triggers/{id}", h.PgDeleteTrigger)
	mux.HandleFunc("GET /api/agents/{key}/prompts", h.PgListPromptVersions)
	mux.HandleFunc("GET /api/agents/{key}/variables", h.PgPromptVars)
	mux.HandleFunc("POST /api/agents/{key}/prompt/preview", h.PgPreviewPrompt)
	mux.HandleFunc("GET /api/agents/{key}/visibility", h.PgGetAgentVisibility)
	mux.HandleFunc("PUT /api/agents/{key}/visibility", h.PgSetAgentVisibility)
	// 内置工具目录（描述/参数默认值可改、按 agent 绑定；key 与 handler 在代码层）
	mux.HandleFunc("GET /api/tools", h.PgListTools)
	mux.HandleFunc("PUT /api/tools/{key}", h.PgUpdateTool)
	mux.HandleFunc("POST /api/tools/custom", h.PgCreateCustomTool)
	mux.HandleFunc("POST /api/tools/custom/test", h.PgTestCustomTool)
	mux.HandleFunc("PUT /api/tools/custom/{key}", h.PgUpdateCustomTool)
	mux.HandleFunc("DELETE /api/tools/custom/{key}", h.PgDeleteCustomTool)
	mux.HandleFunc("POST /api/settings/python/detect", h.PgDetectPython)
	mux.HandleFunc("POST /api/tools/{key}/reset", h.PgResetTool)
	// MCP CRUD
	mux.HandleFunc("GET /api/mcp", h.PgListMCP)
	mux.HandleFunc("POST /api/mcp", h.PgSaveMCP)
	mux.HandleFunc("DELETE /api/mcp/{id}", h.PgDeleteMCP)
	mux.HandleFunc("GET /api/mcp/{id}/tools", h.PgMCPTools)
	mux.HandleFunc("POST /api/mcp/{id}/refresh", h.PgRefreshMCP)
	// 资产同步 — ScopeSentry 数据源
	mux.HandleFunc("GET /api/sync/scopesentry/status", h.SyncSSStatus)
	mux.HandleFunc("POST /api/sync/scopesentry/datasource", h.SyncSSDatasource)
	mux.HandleFunc("GET /api/sync/scopesentry/projects", h.SyncSSProjects)
	mux.HandleFunc("GET /api/sync/scopesentry/tasks", h.SyncSSTasks)
	mux.HandleFunc("POST /api/sync/scopesentry/sync", h.SyncSSRun)
	// Skill CRUD (文件系统)
	mux.HandleFunc("GET /api/skills/git-source", h.SkillGitStatus)
	mux.HandleFunc("POST /api/skills/git-source/sync", h.SkillGitSync)
	mux.HandleFunc("GET /api/skills", h.FsListSkills)
	mux.HandleFunc("POST /api/skills", h.FsCreateSkill)
	mux.HandleFunc("POST /api/skills/upload", h.FsUploadSkill)
	mux.HandleFunc("DELETE /api/skills/{name}", h.FsDeleteSkill)
	mux.HandleFunc("GET /api/skills/missing", h.FsMissingSkills)   // 未命中(想调但不存在)的 skill 名
	mux.HandleFunc("GET /api/skills/{name}/usage", h.FsSkillUsage) // 单个 skill 的最近调用
	mux.HandleFunc("PUT /api/skills/{name}/meta", h.FsUpdateSkillMeta)
	mux.HandleFunc("POST /api/skills/{name}/dirs", h.FsCreateDir)
	mux.HandleFunc("GET /api/skills/{name}/files", h.FsListFiles)
	// {file...} captures path segments including slashes (e.g. scripts/extract.py)
	mux.HandleFunc("GET /api/skills/{name}/files/{file...}", h.FsReadFile)
	mux.HandleFunc("PUT /api/skills/{name}/files/{file...}", h.FsWriteFile)
	mux.HandleFunc("DELETE /api/skills/{name}/files/{file...}", h.FsDeletePath)
	// MCP 资源侧可见性（更具体的 skill 路由会优先匹配）
	mux.HandleFunc("GET /api/visibility/{kind}/{id}", h.PgResourceVisibility)
	mux.HandleFunc("POST /api/visibility/toggle", h.PgToggleVisibility)
	// Skill 可见性（按名称，更具体，优先于上面的通配路由）
	mux.HandleFunc("GET /api/visibility/skill/{name}", h.PgSkillVisibility)
	mux.HandleFunc("POST /api/visibility/skill/toggle", h.PgToggleSkillVisibility)
	// LLM 多 profile
	mux.HandleFunc("GET /api/llm/profiles", h.PgListProfiles)
	mux.HandleFunc("POST /api/llm/profiles", h.PgSaveProfile)
	mux.HandleFunc("DELETE /api/llm/profiles/{id}", h.PgDeleteProfile)
	mux.HandleFunc("POST /api/llm/profiles/active", h.PgActivateProfile)
	mux.HandleFunc("GET /api/llm/retry-policy", h.PgGetLLMRetryPolicy)
	mux.HandleFunc("POST /api/llm/retry-policy", h.PgSaveLLMRetryPolicy)
	mux.HandleFunc("GET /api/llm/pool", h.PgLLMPoolStatus)
	mux.HandleFunc("POST /api/llm/pool/reset", h.PgLLMPoolReset)
	mux.HandleFunc("POST /api/llm/models", h.PgListModels)

	// 拦截规则管理
	mux.HandleFunc("GET /api/intercept/rules", h.InterceptListRules)
	mux.HandleFunc("POST /api/intercept/rules", h.InterceptCreateRule)
	mux.HandleFunc("PUT /api/intercept/rules/{id}", h.InterceptUpdateRule)
	mux.HandleFunc("DELETE /api/intercept/rules/{id}", h.InterceptDeleteRule)
	mux.HandleFunc("POST /api/intercept/rules/{id}/toggle", h.InterceptToggleRule)

	// 资产拦截规则管理（全局黑名单：域名/IP/URL/CIDR）
	mux.HandleFunc("GET /api/asset-intercept/rules", h.AssetInterceptListRules)
	mux.HandleFunc("POST /api/asset-intercept/rules", h.AssetInterceptCreateRule)
	mux.HandleFunc("PUT /api/asset-intercept/rules/{id}", h.AssetInterceptUpdateRule)
	mux.HandleFunc("DELETE /api/asset-intercept/rules/{id}", h.AssetInterceptDeleteRule)
	mux.HandleFunc("POST /api/asset-intercept/rules/{id}/toggle", h.AssetInterceptToggleRule)

	mux.HandleFunc("GET /api/intercept/pending", h.InterceptListPending)
	mux.HandleFunc("GET /api/intercept/pending/{id}", h.InterceptGetOne)
	mux.HandleFunc("POST /api/intercept/pending/{id}/decide", h.InterceptDecide)
	mux.HandleFunc("GET /api/intercept/history", h.InterceptHistory)
	mux.HandleFunc("GET /api/intercept/history/{id}", h.InterceptDetail)
	mux.HandleFunc("GET /api/intercept/history/{id}/execution", h.InterceptExecution)
	mux.HandleFunc("GET /api/intercept/task/{taskID}", h.InterceptListTaskItems)
	mux.HandleFunc("GET /api/intercept/tool-config", h.InterceptGetToolConfig)
	mux.HandleFunc("PUT /api/intercept/tool-config", h.InterceptSetToolConfig)
	mux.HandleFunc("GET /api/intercept/judge", h.InterceptGetJudgeConfig)
	mux.HandleFunc("PUT /api/intercept/judge", h.InterceptSetJudgeConfig)
	mux.HandleFunc("GET /api/intercept/judge/usage", h.InterceptJudgeUsage) // 兜底审批累计 token 用量

	// /api/* goes through CORS + JWT; everything else is served by the embedded
	// frontend (public — auth is enforced client-side and on the API). With the
	// no-embed build the webui handler just 404s (run `next dev` separately).
	api := middleware.CORS(h.RequireAuth(mux))
	root := http.NewServeMux()
	root.Handle("/api/", api)
	root.Handle("/", h.WebUI)
	return root
}
