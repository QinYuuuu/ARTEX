package server

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/component/exploration"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	"github.com/Autumn-27/artex/internal/notifyruntime"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	toolruntime "github.com/Autumn-27/artex/internal/runtime/tool"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
	"github.com/Autumn-27/artex/internal/skillsyncruntime"
	"github.com/Autumn-27/artex/internal/trafficruntime"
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

		var activities explorationruntime.Stream
		if s.engine != nil {
			activities = s.engine.Broadcaster()
		}
		releaseExploration, err := explorationruntime.Bind(&cfg, ctx, activities, explorationChat{s: s})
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
		releaseTools, err := toolruntime.Bind(&cfg, s.toolCatalog(), s.m.customToolRunner())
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
		releaseTraffic, err := trafficruntime.Bind(&cfg, s.m.agentProxy())
		if err != nil {
			s.runtimeErr = err
			return
		}
		releases = append(releases, releaseTraffic)

		s.evidence, err = exploration.NewFindingEvidence(&cfg, s.m.dir)
		if err != nil {
			s.runtimeErr = err
			return
		}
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
