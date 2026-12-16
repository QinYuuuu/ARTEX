package startup

import (
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/agenttool"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	"github.com/Autumn-27/artex/internal/runtime/intercept"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (b *runtimeBindings) bindTasks(s *Setup, policy intercept.Policy, runner hosttool.CustomRunner, releases *runtimeReleases) error {
	cfg, ctx := s.runtimeConfig, b.ctx
	events := &explorationruntime.Publisher{
		Activities:   db.NewExplorationActivityStoreWithDB(s.pg),
		Explorations: db.NewExplorationStoreWithDB(s.pg),
	}
	options, err := settingsruntime.NewAgentOptions(cfg)
	if err != nil {
		return err
	}
	evidence := explorationruntime.NewEvidence(cfg, s.dir)
	jobs := b.jobs
	pending, err := taskruntime.PrepareExecution(s.registry, taskruntime.ExecutionConfig{
		Context: ctx, Users: s.life.userGroup(),
		Tasks: s.taskStore, Settings: s.settingsStore, Nodes: s.nodeStore, Edges: s.edgeStore,
		Profiles: db.NewLLMStoreWithDB(s.pg), Interceptor: policy, Events: events,
		Models: s.models, Options: options, Dir: s.dir, Proxy: runner.Proxy, Recorder: evidence,
		RequestReconcile: func(reconcile func()) { jobs.Reconcile(ctx, reconcile) },
	})
	if err != nil {
		return err
	}
	models := &llmruntime.Execution{
		Runtime: s.models, Dir: s.dir, Proxy: runner.Proxy, Options: options,
		Interceptor: policy, OnApplied: s.registry.NotifyActive,
	}
	if s.pg != nil {
		models.Assembler, err = agenttool.New(cfg, hosttool.Resources{
			Context: ctx, Evidence: evidence, Sync: b.skills, Runner: runner,
			Options: options, Registry: s.registry, Engine: pending.Engine(),
		})
		if err != nil {
			return err
		}
	}
	scheduler, release, err := pending.Bind(cfg, models.Assembler)
	if err := releases.add(release, err); err != nil {
		return err
	}
	if err := releases.add(llmruntime.BindExecution(cfg, *models)); err != nil {
		return err
	}
	if err := releases.add(explorationruntime.Bind(cfg, ctx, events, models)); err != nil {
		return err
	}
	if err := releases.add(convruntime.Bind(cfg, ctx, &convruntime.State{}, llmruntime.ConversationExecution{
		Group: s.life.userGroup(), Models: models,
	})); err != nil {
		return err
	}
	s.scheduler, b.agents = scheduler, models
	return nil
}
