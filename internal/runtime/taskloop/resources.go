// Package taskloop runs planning and worker turns on a shared task lifetime.
package taskloop

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Resolver consults the live task model chain on every wakeup. A missing
// agent means the task is unavailable, even if a global provider exists.
type Resolver func(taskruntime.Handle) (*agent.Planner, *agent.Worker)

// Resources are shared by ordinary planning, deadline settlement, pool workers
// and detached turns. They borrow the application's existing lifecycle.
type Resources struct {
	Runs      *taskruntime.Runs
	Deadlines *taskruntime.Deadlines
	Events    *explorationruntime.Publisher
	Intents   component.TaskIntents
	Resolve   Resolver
}

// clockCtx layers the task's TaskClock (absolute deadline) onto a run's context so
// worker/planner can clamp their wall-clock budget and pick per-run vs task-timeout
// wrap-up words. final marks the coordinator-driven terminal planner round.
func (e *Resources) clockCtx(base context.Context, t taskruntime.Handle, final bool) context.Context {
	dl := e.Deadlines.Deadline(t)
	if dl <= 0 && !final {
		return base // no timeout → unchanged behavior
	}
	return agent.WithTaskClock(base, agent.TaskClock{DeadlineUnix: dl, Final: final})
}
