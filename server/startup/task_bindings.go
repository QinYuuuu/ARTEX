package startup

import (
	"context"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/component/tasks"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/runtime/taskloop"
)

func (b *runtimeBindings) bindTasks(s *Setup, side *sideruntime.State, policy component.InterceptPolicy, releases *runtimeReleases) (taskruntime.EngineReader, error) {
	cfg, ctx := s.runtimeConfig, b.ctx
	turns := &chatruntime.State{}
	b.agents = &llmruntime.TaskExecution{}
	reader, control := s.initTaskExecution(ctx, settings.New(cfg), side, b.agents)
	if err := releases.add(explorationruntime.Bind(cfg, ctx, b.agents.Events, &b.agents.Execution)); err != nil {
		return nil, err
	}
	exec := b.taskExecution(s, control, policy, turns)
	if err := releases.add(taskruntime.BindExecution(cfg, s.registry, reader, exec)); err != nil {
		return nil, err
	}
	if err := b.bindChats(s, turns, releases); err != nil {
		return nil, err
	}
	return reader, nil
}

// Bind loops and controls to one task lifetime before publishing execution.
// The resolver reads the live agent slot installed later in registration.
func (s *Setup) initTaskExecution(ctx context.Context, settings component.Settings, side *sideruntime.State, agents *llmruntime.TaskExecution) (taskruntime.EngineReader, taskruntime.EngineControl) {
	events := &explorationruntime.Publisher{}
	runs := taskruntime.NewRuns()
	runs.Registry = s.registry
	runs.Users = &s.life.users
	deadlines := &taskruntime.Deadlines{Runs: runs, Store: s.taskStore}
	shared := &taskloop.Resources{
		Runs: runs, Deadlines: deadlines, Events: events, Resolve: agents.ResolveTaskAgents,
	}
	if s.pg != nil {
		shared.Intents = tasks.NewIntents()
		events.Writer = activity.NewWriter()
	}
	models := s.models
	planner := &taskloop.Planner{Resources: shared, Store: s.taskStore}
	workers := &taskloop.Workers{Resources: shared, Control: &taskruntime.WorkControl{}, RetryRules: models.WorkerRetryRules}
	reader := taskloop.Reader{Runs: runs, Events: events, GlobalReady: models.Ready, Resolve: shared.Resolve}
	control := workers.TaskControl(side)
	agents.Runs, agents.Events, agents.Control = runs, events, control
	s.scheduler = &taskruntime.Scheduler{
		Context: ctx, Runs: runs, Store: s.taskStore,
		Runner:   &taskloop.Runner{Planner: planner, Workers: workers, Settings: settings},
		Settings: settings, ReadyForTask: reader.ReadyForTask, Events: events, Deadlines: deadlines,
	}
	return reader, control
}

func (b *runtimeBindings) taskExecution(s *Setup, control taskruntime.EngineControl, policy component.InterceptPolicy, turns *chatruntime.State) taskruntime.Execution {
	ctx := b.ctx
	scheduler, workers := s.scheduler, b.jobs
	return taskruntime.Execution{
		Context: ctx, Runner: scheduler.Runner, Tasks: s.taskStore, Interceptor: policy,
		Deletion:  tasks.NewDeletion(s.runtimeConfig, s.dir),
		Admission: scheduler, Engine: control,
		RequestReconcile: func() { workers.Reconcile(ctx, scheduler.Reconcile) },
		Drain:            taskruntime.Drain{Chat: turns, Runs: scheduler.Runs, SideQuestions: b.maintenance.DrainTask},
		EvictAgents:      s.models.EvictTask,
		Goals:            b.agents.DecomposeGoals,
	}
}
