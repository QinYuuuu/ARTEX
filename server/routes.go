package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Autumn-27/artex/api/router"
	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	chatcompat "github.com/Autumn-27/artex/internal/compat/chat"
	companycompat "github.com/Autumn-27/artex/internal/compat/company"
	convcompat "github.com/Autumn-27/artex/internal/compat/conversation"
	dbcompat "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/internal/compat/legacyhttp"
	llmcompat "github.com/Autumn-27/artex/internal/compat/llm"
	settingscompat "github.com/Autumn-27/artex/internal/compat/settings"
	sidecompat "github.com/Autumn-27/artex/internal/compat/siderequest"
	skillcompat "github.com/Autumn-27/artex/internal/compat/skill"
	toolcompat "github.com/Autumn-27/artex/internal/compat/tool"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	"github.com/Autumn-27/artex/traffic"
	"github.com/google/uuid"
)

// Handler preserves the existing entry point while router owns all registration.
// These bindings disappear one business slice at a time as handlers migrate.
func (s *Server) Handler() http.Handler {
	cfg, err := s.httpConfig()
	if err != nil {
		panic(fmt.Errorf("initialize HTTP config: %w", err))
	}
	handler, err := router.NewLegacy(cfg, s.m.dir, s.jwtKey, legacyhttp.Handlers{
		Health:                   s.health,
		Stats:                    s.stats,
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
		AssetInterceptListRules:  s.assetInterceptListRules,
		AssetInterceptCreateRule: s.assetInterceptCreateRule,
		AssetInterceptUpdateRule: s.assetInterceptUpdateRule,
		AssetInterceptDeleteRule: s.assetInterceptDeleteRule,
		AssetInterceptToggleRule: s.assetInterceptToggleRule,
		GetFindingTraffic:        s.getFindingTraffic,
		BindFindingTraffic:       s.bindFindingTraffic,
		EditFindingTraffic:       s.editFindingTraffic,
		GetFindingTrafficDetail:  s.getFindingTrafficDetail,
		GetFindingTrafficBody:    s.getFindingTrafficBody,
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
		state := &interceptruntime.State{}
		if s.m != nil {
			if s.m.interceptState == nil {
				s.m.interceptState = state
			} else {
				state = s.m.interceptState
			}
		}
		releaseState, err := interceptruntime.Bind(&cfg, state)
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseState)
		models := &llmclient.ReviewModels{}
		if s.m != nil {
			if s.m.interceptModels == nil {
				s.m.interceptModels = models
			} else {
				models = s.m.interceptModels
			}
		}
		releaseModels, err := llmclient.BindReviewModels(&cfg, models)
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseModels)
		if s.m != nil && s.m.interceptor == nil {
			policy, err := intercept.New(&cfg)
			if err != nil {
				s.apiErr = err
				return
			}
			s.m.interceptor = policy
		}
		releaseCompanies, err := companycompat.Register(&cfg, companycompat.Bindings{
			CommitDeletionFunc: func(id int64, commit func() (int64, error)) (int64, error) {
				return s.m.commitCompanyDeletion(id, commit)
			},
		})
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseCompanies)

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
		releaseTraffic, err := trafficcompat.Register(&cfg, trafficcompat.Bindings{
			SourceFunc: func() *traffic.Traffic {
				if s.m == nil {
					return nil
				}
				return s.m.Traffic()
			},
			StateFunc: func() dto.TrafficState {
				if s.m == nil {
					return dto.TrafficState{}
				}
				return dto.TrafficState{Enabled: s.m.TrafficEnabled(), Proxy: s.m.ProxyAddr()}
			},
		})
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseTraffic)

		if s.m != nil {
			s.m.sideRequestReleases = append(s.m.sideRequestReleases, releaseResources)
		} else {
			context.AfterFunc(ctx, releaseResources)
		}
		s.apiConfig = &cfg
	})
	return s.apiConfig, s.apiErr
}
