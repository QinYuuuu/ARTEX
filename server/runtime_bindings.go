package server

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/chatruntime"
	explorationcompat "github.com/Autumn-27/artex/internal/compat/exploration"
	settingscompat "github.com/Autumn-27/artex/internal/compat/settings"
	archivecompat "github.com/Autumn-27/artex/internal/compat/taskarchive"
	toolcompat "github.com/Autumn-27/artex/internal/compat/tool"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	"github.com/Autumn-27/artex/internal/notifyruntime"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
	"github.com/Autumn-27/artex/internal/skillsyncruntime"
	"github.com/google/uuid"
)

// RuntimeConfig returns a copy of the component configuration published by New.
// It excludes database credentials and never initializes resources.
func (s *Server) RuntimeConfig() config.Config {
	return *s.runtimeConfig
}

// bindRuntime publishes the shared resource bindings once per owner.
// Config carries an identity value, never services, contexts, or factories.
func (s *Server) bindRuntime() (*config.Config, error) {
	s.runtimeOnce.Do(func() {
		if s.m == nil || s.m.life == nil {
			s.runtimeErr = fmt.Errorf("server lifetime is unavailable")
			return
		}
		life := s.m.life
		life.mu.Lock()
		defer life.mu.Unlock()
		if life.closed {
			s.runtimeErr = fmt.Errorf("server resource owner is closed")
			return
		}
		cfg := config.Config{SkillDir: s.skillDir, FilePath: s.configPath, SideRequestOutputTokens: s.sideRequestOutputTokens}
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
			if s.runtimeErr != nil {
				releaseResources()
			}
		}()
		release, err := sideruntime.Bind(&cfg, ctx, s.side)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, release)
		releaseNotify, err := notifyruntime.Register(&cfg)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseNotify)

		releaseArchives, err := archivecompat.Register(&cfg, s.taskArchiveRuntime())
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseArchives)
		releaseExploration, err := explorationcompat.Register(&cfg, s.explorationRuntime())
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseExploration)

		if s.m.interceptState == nil {
			s.m.interceptState = &interceptruntime.State{}
		}
		releaseState, err := interceptruntime.Bind(&cfg, s.m.interceptState)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseState)
		if s.m.interceptModels == nil {
			s.m.interceptModels = &llmruntime.ReviewModels{}
		}
		releaseModels, err := llmruntime.BindReviewModels(&cfg, s.m.interceptModels)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseModels)
		if s.m.interceptor == nil {
			policy, err := intercept.New(&cfg)
			if err != nil {
				s.runtimeErr = err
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
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseRegistry)

		releaseChatState, err := chatruntime.Bind(&cfg, &s.chatTurns, s.chatExecution())
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseChatState)
		releaseConversationState, err := convruntime.Bind(&cfg, ctx, &s.conversationTurns, s.conversationExecution())
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseConversationState)
		triggerState, err := triggerruntime.New(ctx, &life.users)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releaseTriggerState, err := triggerruntime.Bind(&cfg, triggerState)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseTriggerState)
		releaseSkills, err := skillsyncruntime.Bind(&cfg, ctx, s.skillSync)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseSkills)
		releaseTools, err := toolcompat.Register(&cfg, s.toolRuntime())
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseTools)

		releaseSettingsState, err := settingsruntime.Bind(&cfg, &s.m.settingsState)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseSettingsState)
		releaseSettings, err := settingscompat.Register(&cfg, settingscompat.Bindings{
			TrafficChangedFunc:       s.m.syncBrowserMCPProxy,
			ApplyGlobalProxyFunc:     s.m.applyGlobalProxy,
			ReconcileConcurrencyFunc: func() { life.cron.Reconcile(s.ctx, s.reconcileConcurrency) },
		})
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseSettings)
		releaseTraffic, err := trafficcompat.Register(&cfg, s.m.trafficBindings())
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseTraffic)

		releaseModelRuntime, err := s.bindModelExecution(&cfg)
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseModelRuntime)

		life.releases = append(life.releases, func() {
			// A final write can outlive the periodic worker. Flush before unbinding.
			if s.sideMaintenance != nil {
				s.sideMaintenance.Flush()
			}
			releaseResources()
		})
		s.runtimeConfig = &cfg
	})
	return s.runtimeConfig, s.runtimeErr
}
