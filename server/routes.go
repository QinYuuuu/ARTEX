package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Autumn-27/artex/config"
	"github.com/google/uuid"

	"github.com/Autumn-27/artex/api/router"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	chatcompat "github.com/Autumn-27/artex/internal/compat/chat"
	convcompat "github.com/Autumn-27/artex/internal/compat/conversation"
	dbcompat "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/internal/compat/legacyhttp"
	llmcompat "github.com/Autumn-27/artex/internal/compat/llm"
	settingscompat "github.com/Autumn-27/artex/internal/compat/settings"
	sidecompat "github.com/Autumn-27/artex/internal/compat/siderequest"
	skillcompat "github.com/Autumn-27/artex/internal/compat/skill"
	toolcompat "github.com/Autumn-27/artex/internal/compat/tool"
)

// Handler preserves the existing entry point while router owns all registration.
// These bindings disappear one business slice at a time as handlers migrate.
func (s *Server) Handler() http.Handler {
	cfg, err := s.httpConfig()
	if err != nil {
		panic(fmt.Errorf("initialize HTTP config: %w", err))
	}
	handler, err := router.NewLegacy(cfg, legacyhttp.Handlers{
		AuthStatus:               s.authStatus,
		AuthInit:                 s.authInit,
		AuthLogin:                s.authLogin,
		AuthChangePassword:       s.authChangePassword,
		Health:                   s.health,
		Stats:                    s.stats,
		GetLogs:                  s.getLogs,
		GetLogsHistory:           s.getLogsHistory,
		StreamLogs:               s.streamLogs,
		UpdateCheck:              s.updateCheck,
		UpdateApply:              s.updateApply,
		UpdateRollback:           s.updateRollback,
		UpdateStream:             s.updateStream,
		ListTasks:                s.listTasks,
		CreateTask:               s.createTask,
		PgListTaskCategories:     s.pgListTaskCategories,
		PgCreateTaskCategory:     s.pgCreateTaskCategory,
		PgRenameTaskCategory:     s.pgRenameTaskCategory,
		PgDeleteTaskCategory:     s.pgDeleteTaskCategory,
		UpdateTasksCategoryBatch: s.updateTasksCategoryBatch,
		PgListTaskTemplates:      s.pgListTaskTemplates,
		PgCreateTaskTemplate:     s.pgCreateTaskTemplate,
		PgUpdateTaskTemplate:     s.pgUpdateTaskTemplate,
		PgDeleteTaskTemplate:     s.pgDeleteTaskTemplate,
		GetTask:                  s.getTask,
		UpdateTaskMetadata:       s.updateTaskMetadata,
		UpdateTaskCategory:       s.updateTaskCategory,
		TaskInterceptListRules:   s.taskInterceptListRules,
		TaskInterceptCreateRule:  s.taskInterceptCreateRule,
		TaskInterceptUpdateRule:  s.taskInterceptUpdateRule,
		TaskInterceptDeleteRule:  s.taskInterceptDeleteRule,
		TaskInterceptToggleRule:  s.taskInterceptToggleRule,
		ControlTasksBatch:        s.controlTasksBatch,
		ListTaskArchives:         s.listTaskArchives,
		GetTaskArchive:           s.getTaskArchive,
		QueueTaskArchive:         s.queueTaskArchive,
		QueueTaskArchivesBatch:   s.queueTaskArchivesBatch,
		QueueTaskArchiveRestore:  s.queueTaskArchiveRestore,
		RestoreTaskArchivesBatch: s.restoreTaskArchivesBatch,
		QueueTaskArchiveDelete:   s.queueTaskArchiveDelete,
		DeleteTaskArchivesBatch:  s.deleteTaskArchivesBatch,
		TaskCoverage:             s.taskCoverage,
		TaskCoverageGraph:        s.taskCoverageGraph,
		TaskAssetRefs:            s.taskAssetRefs,
		AttachTaskAssets:         s.attachTaskAssets,
		DetachTaskAsset:          s.detachTaskAsset,
		TaskIntentAssets:         s.taskIntentAssets,
		WsList:                   s.wsList,
		WsRead:                   s.wsRead,
		WsWrite:                  s.wsWrite,
		WsMkdir:                  s.wsMkdir,
		WsDelete:                 s.wsDelete,
		WsDownload:               s.wsDownload,
		WsUpload:                 s.wsUpload,
		TaskScopeList:            s.taskScopeList,
		TaskScopeAdd:             s.taskScopeAdd,
		TaskScopeDelete:          s.taskScopeDelete,
		ListGoals:                s.listGoals,
		AddGoal:                  s.addGoal,
		EditGoal:                 s.editGoal,
		DeleteGoal:               s.deleteGoal,
		ListConstraints:          s.listConstraints,
		AddConstraint:            s.addConstraint,
		EditConstraint:           s.editConstraint,
		DeleteConstraint:         s.deleteConstraint,
		Control:                  s.control,
		UpdateTaskLLMProfiles:    s.updateTaskLLMProfiles,
		TaskLLMResolutionHandler: s.taskLLMResolutionHandler,
		ControlIntent:            s.controlIntent,
		SendWorkerMessage:        s.sendWorkerMessage,
		RerunIntent:              s.rerunIntent,
		RerunBlocked:             s.rerunBlocked,
		SetActive:                s.setActive,
		ListCompanies:            s.listCompanies,
		CreateCompany:            s.createCompany,
		GetCompany:               s.getCompany,
		DeleteCompany:            s.deleteCompany,
		AddCompanyScope:          s.addCompanyScope,
		Reattribute:              s.reattribute,
		Frontier:                 s.frontier,
		Findings:                 s.findings,
		FindingGroups:            s.findingGroups,
		FindingAssetTree:         s.findingAssetTree,
		FindingStats:             s.findingStats,
		FindingsExport:           s.findingsExport,
		GetFinding:               s.getFinding,
		FindingLineage:           s.findingLineage,
		DeepenFinding:            s.deepenFinding,
		ListFindingRetests:       s.listFindingRetests,
		ListActiveFindingRetests: s.listActiveFindingRetests,
		StartFindingRetest:       s.startFindingRetest,
		PatchFinding:             s.patchFinding,
		DeleteFinding:            s.deleteFinding,
		Intents:                  s.intents,
		ExplorationGraph:         s.explorationGraph,
		ExplorationNodes:         s.explorationNodes,
		Activity:                 s.activity,
		ActivityHistory:          s.activityHistory,
		MainSessions:             s.mainSessions,
		NewMainSession:           s.newMainSession,
		StreamActivity:           s.streamActivity,
		ActivityDetail:           s.activityDetail,
		TokenStats:               s.tokenStats,
		TokenDailyStats:          s.tokenDailyStats,
		ConversationTokens:       s.conversationTokens,
		GetAudit:                 s.getAudit,
		Gc:                       s.gc,
		GetTraffic:               s.getTraffic,
		GetTrafficHosts:          s.getTrafficHosts,
		DeleteTraffic:            s.deleteTraffic,
		DeleteTrafficHosts:       s.deleteTrafficHosts,
		DeleteAllTraffic:         s.deleteAllTraffic,
		GetTrafficExchange:       s.getTrafficExchange,
		GetTrafficBlob:           s.getTrafficBlob,
		NotifyMeta:               s.notifyMeta,
		NotifyListChannels:       s.notifyListChannels,
		NotifyCreateChannel:      s.notifyCreateChannel,
		NotifyUpdateChannel:      s.notifyUpdateChannel,
		NotifyDeleteChannel:      s.notifyDeleteChannel,
		NotifyTestChannel:        s.notifyTestChannel,
		NotifyListDeliveries:     s.notifyListDeliveries,
		NotifyRetryDelivery:      s.notifyRetryDelivery,
		TestWebSearch:            s.testWebSearch,
		GetReport:                s.getReport,
		PgDeleteTask:             s.pgDeleteTask,
		PgListAgents:             s.pgListAgents,
		PgCreateAgent:            s.pgCreateAgent,
		PgGetAgent:               s.pgGetAgent,
		PgUpdateAgent:            s.pgUpdateAgent,
		PgDeleteAgent:            s.pgDeleteAgent,
		PgSaveAgentConfig:        s.pgSaveAgentConfig,
		PgSavePrompt:             s.pgSavePrompt,
		PgResetPrompt:            s.pgResetPrompt,
		PgSaveWrapup:             s.pgSaveWrapup,
		PgResetWrapup:            s.pgResetWrapup,
		PgSaveTaskTimeoutWrapup:  s.pgSaveTaskTimeoutWrapup,
		PgResetTaskTimeoutWrapup: s.pgResetTaskTimeoutWrapup,
		PgListTriggers:           s.pgListTriggers,
		PgCreateTrigger:          s.pgCreateTrigger,
		PgUpdateTrigger:          s.pgUpdateTrigger,
		PgDeleteTrigger:          s.pgDeleteTrigger,
		PgListPromptVersions:     s.pgListPromptVersions,
		PgPromptVars:             s.pgPromptVars,
		PgPreviewPrompt:          s.pgPreviewPrompt,
		PgGetAgentVisibility:     s.pgGetAgentVisibility,
		PgSetAgentVisibility:     s.pgSetAgentVisibility,
		PgListMCP:                s.pgListMCP,
		PgSaveMCP:                s.pgSaveMCP,
		PgDeleteMCP:              s.pgDeleteMCP,
		PgMCPTools:               s.pgMCPTools,
		PgRefreshMCP:             s.pgRefreshMCP,
		SyncSSStatus:             s.syncSSStatus,
		SyncSSDatasource:         s.syncSSDatasource,
		SyncSSProjects:           s.syncSSProjects,
		SyncSSTasks:              s.syncSSTasks,
		SyncSSRun:                s.syncSSRun,
		PgResourceVisibility:     s.pgResourceVisibility,
		PgToggleVisibility:       s.pgToggleVisibility,
		PgSkillVisibility:        s.pgSkillVisibility,
		PgToggleSkillVisibility:  s.pgToggleSkillVisibility,
		InterceptListRules:       s.interceptListRules,
		InterceptCreateRule:      s.interceptCreateRule,
		InterceptUpdateRule:      s.interceptUpdateRule,
		InterceptDeleteRule:      s.interceptDeleteRule,
		InterceptToggleRule:      s.interceptToggleRule,
		AssetInterceptListRules:  s.assetInterceptListRules,
		AssetInterceptCreateRule: s.assetInterceptCreateRule,
		AssetInterceptUpdateRule: s.assetInterceptUpdateRule,
		AssetInterceptDeleteRule: s.assetInterceptDeleteRule,
		AssetInterceptToggleRule: s.assetInterceptToggleRule,
		InterceptListPending:     s.interceptListPending,
		InterceptGetOne:          s.interceptGetOne,
		InterceptDecide:          s.interceptDecide,
		InterceptHistory:         s.interceptHistory,
		InterceptDetail:          s.interceptDetail,
		InterceptExecution:       s.interceptExecution,
		InterceptListTaskItems:   s.interceptListTaskItems,
		InterceptGetToolConfig:   s.interceptGetToolConfig,
		InterceptSetToolConfig:   s.interceptSetToolConfig,
		InterceptGetJudgeConfig:  s.interceptGetJudgeConfig,
		InterceptSetJudgeConfig:  s.interceptSetJudgeConfig,
		InterceptJudgeUsage:      s.interceptJudgeUsage,
		GetFindingTraffic:        s.getFindingTraffic,
		BindFindingTraffic:       s.bindFindingTraffic,
		EditFindingTraffic:       s.editFindingTraffic,
		GetFindingTrafficDetail:  s.getFindingTrafficDetail,
		GetFindingTrafficBody:    s.getFindingTrafficBody,
		RequireAuth:              s.requireAuth,
		WebUI:                    s.webuiHandler(),
	})
	if err != nil {
		panic(fmt.Errorf("initialize router: %w", err))
	}
	return handler
}

// httpConfig publishes the legacy resource bindings once per owner.
// Config carries an identity value, never services, contexts, or factories.
func (s *Server) httpConfig() (*config.Config, error) {
	s.apiOnce.Do(func() {
		if s.m != nil {
			s.m.mu.Lock()
			defer s.m.mu.Unlock()
			if s.m.sideRequestsClosed {
				s.apiErr = fmt.Errorf("side request resource owner is closed")
				return
			}
		}
		cfg := config.Load()
		cfg.SkillDir = s.skillDir // Preserve the directory already resolved at startup.
		cfg.RuntimeID = uuid.NewString()
		ctx := s.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		var releases []func()
		releaseResources := func() {
			for i := len(releases) - 1; i >= 0; i-- {
				releases[i]()
			}
		}
		defer func() {
			if s.apiErr != nil {
				releaseResources()
			}
		}()
		release, err := sidecompat.Register(&cfg, ctx, sidecompat.Bindings{
			PrepareRequest: s.prepareSideRequest,
			ReadHistory:    s.sideRequestHistory,
			SubmitRequest:  s.submitSideRequest,
			ClearHistory:   s.clearSideRequests,
			ReadRequest:    s.sideRequest,
			CancelRequest:  s.cancelSideRequest,
		})
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, release)
		var pg *db.DB
		if s.m != nil {
			pg = s.m.pg
		}
		releaseDB, err := dbcompat.Register(&cfg, pg)
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseDB)
		releaseChat, err := chatcompat.Register(&cfg, chatcompat.Bindings{
			PrepareTask:   s.prepareChat,
			SendMessage:   s.sendChat,
			TaskStatus:    s.chatStatus,
			StopTask:      s.stopTaskChat,
			BeginUpload:   s.prepareChatUpload,
			SaveFile:      s.saveChatUpload,
			ReleaseUpload: s.finishChatUpload,
		})
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseChat)
		releaseConversations, err := convcompat.Register(&cfg, s.conversationRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseConversations)
		releaseSkills, err := skillcompat.Register(&cfg, skillcompat.Bindings{
			RootFunc: s.skillRoot,
			StatusFunc: func() (dto.SkillSyncStatus, bool) {
				if s.skillSync == nil {
					return dto.SkillSyncStatus{}, false
				}
				return s.skillSync.Status(), true
			},
			StartFunc: func() error { return s.skillSync.Start(ctx) },
		})
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseSkills)
		releaseTools, err := toolcompat.Register(&cfg, s.toolRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseTools)

		releaseLLM, err := llmcompat.Register(&cfg, s.llmRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseLLM)
		releaseSettings, err := settingscompat.Register(&cfg, s.settingsRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseSettings)
		if s.m != nil {
			s.m.sideRequestReleases = append(s.m.sideRequestReleases, releaseResources)
		} else {
			context.AfterFunc(ctx, releaseResources)
		}
		s.apiConfig = &cfg
	})
	return s.apiConfig, s.apiErr
}
