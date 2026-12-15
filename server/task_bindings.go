package server

import (
	"context"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/component/tasks"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/runtime/taskloop"
)

// Bind loops and controls to one task lifetime before publishing execution.
// The resolver reads the live agent slot installed later in registration.
func (s *Server) initTaskExecution(ctx context.Context, settings component.Settings) (taskruntime.EngineReader, taskruntime.EngineControl) {
	runs := taskruntime.NewRuns()
	runs.Registry = s.taskRegistry()
	runs.Users = &s.life.users
	deadlines := &taskruntime.Deadlines{Runs: runs, Store: s.taskStore}
	shared := &taskloop.Resources{
		Runs: runs, Deadlines: deadlines, Events: &s.events, Resolve: s.agents.ResolveTaskAgents,
	}
	if s.pg != nil {
		shared.Intents = tasks.NewIntents()
		s.events.Writer = activity.NewWriter()
	}
	models := s.modelRuntime()
	planner := &taskloop.Planner{Resources: shared, Store: s.taskStore}
	workers := &taskloop.Workers{Resources: shared, Control: &taskruntime.WorkControl{}, RetryRules: models.WorkerRetryRules}
	reader := taskloop.Reader{Runs: runs, Events: &s.events, GlobalReady: models.Ready, Resolve: shared.Resolve}
	control := workers.TaskControl(s.side)
	s.agents.Runs, s.agents.Events, s.agents.Control = runs, &s.events, control
	s.scheduler = taskruntime.Scheduler{
		Context: ctx, Runs: runs, Store: s.taskStore,
		Runner:   &taskloop.Runner{Planner: planner, Workers: workers, Settings: settings},
		Settings: settings, ReadyForTask: reader.ReadyForTask, Events: &s.events, Deadlines: deadlines,
	}
	return reader, control
}

func (s *Server) taskExecution(ctx context.Context, control taskruntime.EngineControl) taskruntime.Execution {
	return taskruntime.Execution{
		Context: ctx, Runner: s.scheduler.Runner, Tasks: s.taskStore, Interceptor: s.interceptor,
		Deletion:  tasks.NewDeletion(s.resourceConfig, s.dir),
		Admission: &s.scheduler, Engine: control,
		RequestReconcile: func() { s.life.cron.Reconcile(ctx, s.scheduler.Reconcile) },
		Drain: taskruntime.Drain{
			Chat: &s.chatTurns, Runs: s.scheduler.Runs,
			SideQuestions: func(ctx context.Context, id string) error {
				if s.sideMaintenance == nil {
					return nil
				}
				return s.sideMaintenance.DrainTask(ctx, id)
			},
		},
		EvictAgents: s.modelRuntime().EvictTask,
		Goals:       s.agents.DecomposeGoals,
	}
}
