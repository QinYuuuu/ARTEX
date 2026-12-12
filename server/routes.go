package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Autumn-27/artex/api/router"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/chatruntime"
	agentscompat "github.com/Autumn-27/artex/internal/compat/agents"
	convcompat "github.com/Autumn-27/artex/internal/compat/conversation"
	explorationcompat "github.com/Autumn-27/artex/internal/compat/exploration"
	llmcompat "github.com/Autumn-27/artex/internal/compat/llm"
	settingscompat "github.com/Autumn-27/artex/internal/compat/settings"
	sidecompat "github.com/Autumn-27/artex/internal/compat/siderequest"
	archivecompat "github.com/Autumn-27/artex/internal/compat/taskarchive"
	toolcompat "github.com/Autumn-27/artex/internal/compat/tool"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	"github.com/Autumn-27/artex/internal/llmruntime"
	"github.com/Autumn-27/artex/internal/notifyruntime"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/skillsyncruntime"
	"github.com/google/uuid"
)

// Handler preserves the existing entry point while router owns all registration.
func (s *Server) Handler() http.Handler {
	cfg, err := s.httpConfig()
	if err != nil {
		panic(fmt.Errorf("initialize HTTP config: %w", err))
	}
	handler, err := router.New(cfg, s.m.dir, BuildVersion, s.jwtKey)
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
			if s.m.closed {
				s.apiErr = fmt.Errorf("server resource owner is closed")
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
			ReadyFunc:          func() bool { return s.side != nil },
			LatestSnapshotFunc: s.latestSideSnapshot,
			CheckModelFunc: func(model dto.SideQuestionModel) error {
				_, err := s.sideProvider(model)
				return err
			},
			RunsFunc: func() *sideruntime.State {
				if s.side == nil {
					return nil
				}
				return s.side.runs
			},
			ProviderFunc: s.sideProvider,
			RunFunc:      s.runSide,
		})
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, release)
		releaseNotify, err := notifyruntime.Register(&cfg)
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseNotify)

		releaseArchives, err := archivecompat.Register(&cfg, s.taskArchiveRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseArchives)
		releaseExploration, err := explorationcompat.Register(&cfg, s.explorationRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseExploration)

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
		models := &llmruntime.ReviewModels{}
		if s.m != nil {
			if s.m.interceptModels == nil {
				s.m.interceptModels = models
			} else {
				models = s.m.interceptModels
			}
		}
		releaseModels, err := llmruntime.BindReviewModels(&cfg, models)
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
		var reader taskruntime.EngineReader
		if s.engine != nil {
			reader = s.engine
		}
		releaseRegistry, err := taskruntime.BindExecution(&cfg, s.m.taskRegistry(), reader, s.taskExecution(ctx))
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseRegistry)

		releaseChatState, err := chatruntime.Bind(&cfg, &s.chatTurns, s.chatExecution())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseChatState)
		releaseConversations, err := convcompat.Register(&cfg, s.conversationRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseConversations)
		releaseSkills, err := skillsyncruntime.Bind(&cfg, ctx, s.skillSync)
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

		releaseAgents, err := agentscompat.Register(&cfg, s.agentsRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseAgents)
		releaseLLM, err := llmcompat.Register(&cfg, s.llmRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseLLM)
		releaseModelRuntime, err := llmruntime.Bind(&cfg, s.m.modelRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseModelRuntime)
		releaseProfiles, err := llmruntime.BindProfileResolver(&cfg, taskProfileResolver{s: s})
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseProfiles)
		releaseSettings, err := settingscompat.Register(&cfg, s.settingsRuntime())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseSettings)
		releaseTraffic, err := trafficcompat.Register(&cfg, s.m.trafficBindings())
		if err != nil {
			s.apiErr = err
			return
		}
		releases = append(releases, releaseTraffic)

		if s.m != nil {
			s.m.resourceReleases = append(s.m.resourceReleases, releaseResources)
		} else {
			context.AfterFunc(ctx, releaseResources)
		}
		s.apiConfig = &cfg
	})
	return s.apiConfig, s.apiErr
}
