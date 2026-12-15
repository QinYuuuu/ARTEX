package server

import (
	"context"
	"errors"

	"github.com/Autumn-27/artex/component/exploration"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	"github.com/Autumn-27/artex/internal/notifyruntime"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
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

// runtimeReleases unwinds successful bindings in reverse registration order,
// both on partial startup failure and after the last user has stopped.
type runtimeReleases []func()

func (r *runtimeReleases) add(release func(), err error) error {
	if err != nil {
		return err
	}
	*r = append(*r, release)
	return nil
}

func (r runtimeReleases) release() {
	for i := len(r) - 1; i >= 0; i-- {
		r[i]()
	}
}

func (s *Server) bindRuntime() (*config.Config, error) {
	s.runtimeOnce.Do(func() {
		if s.life == nil {
			s.runtimeErr = errors.New("server lifetime is unavailable")
			return
		}
		s.life.mu.Lock()
		defer s.life.mu.Unlock()
		if s.life.closed {
			s.runtimeErr = errors.New("server resource owner is closed")
			return
		}
		s.runtimeConfig, s.runtimeErr = s.registerRuntime()
	})
	return s.runtimeConfig, s.runtimeErr
}

// registerRuntime runs under Lifetime.mu. Hand ownership to Shutdown only
// after all bindings succeed.
func (s *Server) registerRuntime() (_ *config.Config, err error) {
	life := s.life
	cfg := config.Config{
		RuntimeID:               uuid.NewString(),
		SkillDir:                s.skillDir,
		FilePath:                s.configPath,
		SideRequestOutputTokens: s.sideRequestOutputTokens,
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var releases runtimeReleases
	defer func() {
		if err != nil {
			releases.release()
		}
	}()

	if err := releases.add(sideruntime.Bind(&cfg, ctx, s.side)); err != nil {
		return nil, err
	}
	if err := releases.add(notifyruntime.Register(&cfg)); err != nil {
		return nil, err
	}

	reader, control := s.initTaskExecution(ctx, settings.New(&cfg))
	// Bind the field by address so both chat bindings see the execution
	// installed later by bindModelExecution.
	if err := releases.add(explorationruntime.Bind(&cfg, ctx, &s.events, &s.agents.Execution)); err != nil {
		return nil, err
	}

	if err := s.bindIntercept(&cfg, &releases); err != nil {
		return nil, err
	}
	if err := releases.add(taskruntime.BindExecution(&cfg, s.taskRegistry(), reader, s.taskExecution(ctx, control))); err != nil {
		return nil, err
	}

	if err := releases.add(chatruntime.Bind(&cfg, &s.chatTurns, llmruntime.TaskChatExecution{
		Context: ctx, Models: &s.agents, Admission: &s.scheduler, Sessions: db.NewMainSessionStoreWithDB(s.pg),
	})); err != nil {
		return nil, err
	}
	if err := releases.add(convruntime.Bind(&cfg, ctx, &s.conversationTurns, llmruntime.ConversationExecution{Admission: &life.users, Models: &s.agents.Execution})); err != nil {
		return nil, err
	}
	triggerState, err := triggerruntime.New(ctx, &life.users)
	if err != nil {
		return nil, err
	}
	if err := releases.add(triggerruntime.Bind(&cfg, triggerState)); err != nil {
		return nil, err
	}
	if err := releases.add(skillsyncruntime.Bind(&cfg, ctx, s.skillSync)); err != nil {
		return nil, err
	}
	if err := releases.add(toolruntime.Bind(&cfg, hosttool.Catalog(), s.customToolRunner())); err != nil {
		return nil, err
	}

	if err := releases.add(settingsruntime.Bind(&cfg, &s.settingsState)); err != nil {
		return nil, err
	}
	if err := releases.add(trafficruntime.Bind(&cfg, s.agentProxy())); err != nil {
		return nil, err
	}

	s.evidence, err = exploration.NewFindingEvidence(&cfg, s.dir)
	if err != nil {
		return nil, err
	}
	if err := releases.add(s.bindModelExecution(&cfg, reader)); err != nil {
		return nil, err
	}
	// NewGoals resolves the model operation from the task binding above.
	s.scheduler.Goals, err = tasks.NewGoals(&cfg)
	if err != nil {
		return nil, err
	}

	life.releases = append(life.releases, func() {
		// A final write can outlive the periodic worker. Flush before unbinding.
		if s.sideMaintenance != nil {
			s.sideMaintenance.Flush()
		}
		releases.release()
	})
	return &cfg, nil
}

// Both runtime identities refer to the same policy and state.
func (s *Runtime) bindIntercept(cfg *config.Config, releases *runtimeReleases) error {
	if s.interceptState == nil {
		s.interceptState = &interceptruntime.State{}
	}
	if err := releases.add(interceptruntime.Bind(cfg, s.interceptState)); err != nil {
		return err
	}
	if s.interceptModels == nil {
		s.interceptModels = &llmruntime.ReviewModels{}
	}
	if err := releases.add(llmruntime.BindReviewModels(cfg, s.interceptModels)); err != nil {
		return err
	}
	if s.interceptor == nil {
		policy, err := intercept.New(cfg)
		if err != nil {
			return err
		}
		s.interceptor = policy
	}
	return nil
}
