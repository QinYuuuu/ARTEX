package startup

import (
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/component/agentoptions"
	"github.com/Autumn-27/artex/component/agenttool"
	"github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/db"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (b *runtimeBindings) bindTasks(s *Setup, side *sideruntime.State, policy component.Intercept, runner hosttool.CustomRunner, releases *runtimeReleases) error {
	cfg, ctx := s.runtimeConfig, b.ctx
	turns := &chatruntime.State{}
	events := &explorationruntime.Publisher{}
	if s.pg != nil {
		events.Writer = activity.NewWriter()
	}
	options, err := agentoptions.New(cfg)
	if err != nil {
		return err
	}
	jobs := b.jobs
	pending, err := taskruntime.PrepareExecution(s.registry, taskruntime.ExecutionConfig{
		Context: ctx, Users: s.life.userGroup(),
		Tasks: s.taskStore, Settings: s.settingsStore, Nodes: s.nodeStore, Profiles: db.NewLLMStoreWithDB(s.pg),
		Recovery: tasks.NewRecovery(), Intents: tasks.NewIntents(), Goals: tasks.NewGoals(), Interceptor: policy,
		Events: events, Chat: turns, Side: side, DrainSide: b.maintenance.DrainTask,
		Models: s.models, Options: options, Dir: s.dir, Proxy: runner.Proxy, Recorder: b.evidence,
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
		models.Assembler, err = agenttool.New(cfg, agenttool.Resources{
			Context: ctx, Evidence: b.evidence, Sync: b.skills, Runner: runner,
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
	if err := releases.add(chatruntime.Bind(cfg, turns, chatruntime.TaskChatExecution{
		Context: ctx, Dir: s.dir, Events: events, Scheduler: scheduler, Sessions: db.NewMainSessionStoreWithDB(s.pg),
	})); err != nil {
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
