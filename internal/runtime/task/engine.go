package task

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/activity"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/siderequest"
)

// PauseCause names the reason a runtime pause is requested. The task loop adapter
// maps it to the engine's existing cancellation cause.
type PauseCause int

const (
	PauseByUser PauseCause = iota
	PauseByOrchestrator
	PauseOnReload
)

// Activity is the runtime-owned subset of an activity record. The loop
// adapter converts it to and from the persistence/broadcast representation.
type Activity struct {
	Worker   string
	Kind     string
	Summary  string
	Detail   string
	Metadata []byte
	IsError  bool
}

type engine struct {
	*workers
	planner     *planner
	settings    component.Settings
	side        *siderequest.State
	globalReady func() bool
}

func (e *engine) Ready() bool                  { return e.globalReady() }
func (e *engine) LastActivity(id string) int64 { return e.Events.LastActivity(id) }
func (e *engine) ReadyForTask(h Handle) bool {
	p, w := e.Resolve(h)
	return p != nil && w != nil
}

func (c *engine) Settling(id string) bool { return c.Deadlines.IsSettling(id) }

func (c *engine) Pause(id string, cause PauseCause) {
	switch cause {
	case PauseOnReload:
		c.runState.Pause(id, agent.AbortPausedOnReload)
	case PauseByOrchestrator:
		c.runState.Pause(id, agent.AbortPausedByOrchestrator)
	default:
		c.runState.Pause(id, agent.AbortPausedByUser)
	}
}

func (c *engine) CancelWorkerSide(taskID string, expID, iid int64) {
	c.side.CancelWorker(taskID, expID, iid)
}

func (c *engine) Touch(h Handle) { c.Events.Touch(h.TaskID()) }

func (c *engine) EmitActivity(h Handle, a Activity) dto.Activity {
	record := dto.ActivityEvent{
		IsError:  a.IsError,
		Worker:   a.Worker,
		Kind:     a.Kind,
		Summary:  a.Summary,
		Detail:   a.Detail,
		Metadata: a.Metadata,
	}
	return activity.FromEvent(c.Events.Emit(h.Info(), record))
}

func (r *engine) StartDeadline(ctx context.Context, t Handle) {
	r.Deadlines.Start(ctx, t, r.planner.finalRound)
}

func (r *engine) StopTask(id string) {
	r.runState.StopTask(id, func() {
		r.Events.Forget(id)
		r.planner.Forget(id)
		r.Deadlines.Reset(id)
	})
}

func (r *engine) Run(ctx context.Context, t Handle) {
	info := t.Info()
	workers := r.settings.Workers()
	loops := make([]func(context.Context), 0, 1+workers)
	loops = append(loops, func(ctx context.Context) { r.planner.Loop(ctx, t) })
	for i := range workers {
		name := fmt.Sprintf("work#%d", i+1)
		loops = append(loops, func(ctx context.Context) { r.workers.Loop(ctx, t, name) })
	}
	if !r.runState.StartLoops(ctx, t, func() { r.Events.Touch(info.ID) }, loops...) {
		return
	}
	r.StartDeadline(ctx, t)
	// Include both open and running intents. A worker may have already claimed
	// a seed between loop startup and this check.
	if has, _ := r.Intents.HasActiveIntent(info.ExplorationID); !has {
		t.Notify()
	}
}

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
