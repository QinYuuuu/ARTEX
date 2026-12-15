package task

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
)

// agentResolver consults the live task model chain on every wakeup. A missing
// agent means the task is unavailable, even if a global provider exists.
type agentResolver func(Handle) (*agent.Planner, *agent.Worker)

// loopResources are shared by ordinary planning, deadline settlement, pool workers
// and detached turns. They borrow the application's existing lifecycle.
type loopResources struct {
	*runState
	Deadlines *deadlines
	Events    *explorationruntime.Publisher
	Intents   component.TaskIntents
	Resolve   agentResolver
}

// clockCtx layers the task's TaskClock (absolute deadline) onto a run's context so
// worker/planner can clamp their wall-clock budget and pick per-run vs task-timeout
// wrap-up words. final marks the coordinator-driven terminal planner round.
func (e *loopResources) clockCtx(base context.Context, t Handle, final bool) context.Context {
	dl := e.Deadlines.Deadline(t)
	if dl <= 0 && !final {
		return base // no timeout → unchanged behavior
	}
	return agent.WithTaskClock(base, agent.TaskClock{DeadlineUnix: dl, Final: final})
}
