package server

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/runtime/taskloop"
)

// initTaskExecution wires the task lifetime before publishing task bindings.
// Resolve observes the model execution installed later during registration.
func (s *TaskCoordinator) initTaskExecution() {
	runs := taskruntime.NewRuns()
	runs.Registry = s.taskRegistry()
	runs.Users = &s.life.users
	s.runs = runs
	s.deadlines.Runs, s.deadlines.Store = runs, s.taskStore
	shared := &taskloop.Resources{
		Runs: runs, Deadlines: &s.deadlines, Events: &s.events,
		Resolve: s.agents.ResolveTaskAgents,
	}
	if s.pg != nil {
		shared.Intents = tasks.NewIntents()
		s.events.Writer = activity.NewWriter()
	}
	models := s.modelRuntime()
	planner := &taskloop.Planner{Resources: shared, Store: s.taskStore}
	workers := &taskloop.Workers{Resources: shared, Control: &s.work, RetryRules: models.WorkerRetryRules}
	s.finalRound = planner.FinalRound
	s.reader = taskReader{Runs: runs, events: &s.events, ready: models.Ready, resolve: shared.Resolve}
	s.runner = taskRunner{
		Resources: shared, planner: planner, workers: workers,
		tasks: s.taskStore, interceptor: s.interceptor, settings: s.settings,
	}
	s.control = taskControl{
		agentControl: s.agentControl(), Runs: runs, Workers: workers,
		deadlines: &s.deadlines, side: s.side,
	}
}

// taskRunner starts and drains a task's producers under the same delete barrier.
type taskRunner struct {
	*taskloop.Resources
	planner     *taskloop.Planner
	workers     *taskloop.Workers
	settings    component.Settings
	tasks       db.TaskStore
	interceptor component.InterceptPolicy
}

func (r taskRunner) BeginOperation(id string) (func(), bool) {
	if !r.Runs.BeginTaskOperation(id) {
		return nil, false
	}
	return func() { r.Runs.EndTaskOperation(id) }, true
}

func (r taskRunner) StopTask(id string) {
	r.Runs.StopTask(id, func() {
		r.Events.Forget(id)
		r.planner.Forget(id)
		r.Deadlines.Reset(id)
	})
}

func (r taskRunner) Run(ctx context.Context, t taskruntime.Handle) {
	info := t.Info()
	workers := r.settings.Workers()
	loops := make([]func(context.Context), 0, 1+workers)
	loops = append(loops, func(ctx context.Context) { r.planner.Loop(ctx, t) })
	for i := range workers {
		name := fmt.Sprintf("work#%d", i+1)
		loops = append(loops, func(ctx context.Context) { r.workers.Loop(ctx, t, name) })
	}
	if !r.Runs.StartLoops(ctx, t, func() { r.Events.Touch(info.ID) }, loops...) {
		return
	}
	r.Deadlines.Start(ctx, t, r.planner.FinalRound)
	// Include both open and running intents. A worker may have already claimed
	// a seed between loop startup and this check.
	if has, _ := r.Intents.HasActiveIntent(info.ExplorationID); !has {
		t.Notify()
	}
}
