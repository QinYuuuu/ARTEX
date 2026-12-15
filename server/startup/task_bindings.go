package startup

import (
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/component/tasks"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (b *runtimeBindings) bindTasks(s *Setup, side *sideruntime.State, policy component.Intercept, releases *runtimeReleases) error {
	cfg, ctx := s.runtimeConfig, b.ctx
	turns := &chatruntime.State{}
	events := &explorationruntime.Publisher{}
	b.agents = &llmruntime.TaskExecution{Events: events}
	var intents component.TaskIntents
	if s.pg != nil {
		intents = tasks.NewIntents()
		events.Writer = activity.NewWriter()
	}
	if err := releases.add(explorationruntime.Bind(cfg, ctx, events, &b.agents.Execution)); err != nil {
		return err
	}
	jobs := b.jobs
	scheduler, release, err := taskruntime.BindExecution(cfg, s.registry, taskruntime.ExecutionConfig{
		Context: ctx, Users: &s.life.users, Tasks: s.taskStore, Settings: settings.New(cfg),
		Intents: intents, Interceptor: policy, Deletion: tasks.NewDeletion(cfg, s.dir),
		Events: events, Chat: turns, Side: side, DrainSide: b.maintenance.DrainTask,
		Models: s.models, Agents: b.agents,
		RequestReconcile: func(reconcile func()) { jobs.Reconcile(ctx, reconcile) },
	})
	if err := releases.add(release, err); err != nil {
		return err
	}
	s.scheduler = scheduler
	b.agents.Engine = scheduler.Engine()
	return b.bindChats(s, turns, releases)
}
