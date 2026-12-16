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
	resources   *loopResources
	planner     *planner
	workers     *workers
	control     *workControl
	settings    component.Settings
	side        *siderequest.State
	globalReady func() bool
}

var _ Engine = (*engine)(nil)

func (e *engine) Ready() bool { return e.globalReady() }
func (e *engine) ReadyForTask(h Handle) bool {
	p, w := e.resources.Resolve(h)
	return p != nil && w != nil
}

func (e *engine) Started(id string) bool         { return e.resources.Runs.Started(id) }
func (e *engine) IsPaused(id string) bool        { return e.resources.Runs.IsPaused(id) }
func (e *engine) IsDeleting(id string) bool      { return e.resources.Runs.IsDeleting(id) }
func (e *engine) ActiveLLMCalls(id string) int64 { return e.resources.Runs.ActiveLLMCalls(id) }
func (e *engine) LastActivity(id string) int64   { return e.resources.Events.LastActivity(id) }
func (e *engine) Settling(id string) bool        { return e.resources.Deadlines.IsSettling(id) }

func (e *engine) BeginTurn(ctx context.Context) (context.Context, func(), bool) {
	return e.resources.Runs.BeginTurn(ctx)
}

func (e *engine) LookupExact(id string) (Handle, bool) {
	return e.resources.Runs.LookupExact(id)
}

func (e *engine) BeginLLMCall(id string) { e.resources.Runs.BeginLLMCall(id) }
func (e *engine) EndLLMCall(id string)   { e.resources.Runs.EndLLMCall(id) }

func (e *engine) BeginOperation(id string) (func(), bool) {
	return e.resources.Runs.BeginOperation(id)
}

func (e *engine) Pause(id string, cause PauseCause) {
	switch cause {
	case PauseOnReload:
		e.resources.Runs.Pause(id, agent.AbortPausedOnReload)
	case PauseByOrchestrator:
		e.resources.Runs.Pause(id, agent.AbortPausedByOrchestrator)
	default:
		e.resources.Runs.Pause(id, agent.AbortPausedByUser)
	}
}

func (e *engine) Resume(t Handle) { e.resources.Runs.Resume(t) }

func (e *engine) KillWork(intentID int64) error { return e.control.KillWork(intentID) }

func (e *engine) SteerWork(intentID int64, message string) error {
	return e.control.SteerWork(intentID, message)
}

func (e *engine) ControlWork(ctx context.Context, intentID int64, action string) error {
	return e.control.ControlWork(ctx, intentID, action)
}

func (e *engine) RunDetachedIntent(ctx context.Context, t Handle, intentID int64, requestID, message, agentMessage string) error {
	return e.workers.RunDetachedIntent(ctx, t, intentID, requestID, message, agentMessage)
}

func (e *engine) CancelWorkerSide(taskID string, expID, iid int64) {
	e.side.CancelWorker(taskID, expID, iid)
}

func (e *engine) Touch(h Handle) { e.resources.Events.Touch(h.TaskID()) }

func (e *engine) EmitActivity(h Handle, a Activity) dto.Activity {
	record := dto.ActivityEvent{
		IsError:  a.IsError,
		Worker:   a.Worker,
		Kind:     a.Kind,
		Summary:  a.Summary,
		Detail:   a.Detail,
		Metadata: a.Metadata,
	}
	return activity.FromEvent(e.resources.Events.Emit(h.Info(), record))
}

func (e *engine) StartDeadline(ctx context.Context, t Handle) {
	e.resources.Deadlines.Start(ctx, t, e.planner.finalRound)
}

func (e *engine) StopTask(id string) {
	e.resources.Runs.StopTask(id, func() {
		e.resources.Events.Forget(id)
		e.planner.Forget(id)
		e.resources.Deadlines.Reset(id)
	})
}

func (e *engine) Run(ctx context.Context, t Handle) {
	info := t.Info()
	workers := e.settings.Workers()
	loops := make([]func(context.Context), 0, 1+workers)
	loops = append(loops, func(ctx context.Context) { e.planner.Loop(ctx, t) })
	for i := range workers {
		name := fmt.Sprintf("work#%d", i+1)
		loops = append(loops, func(ctx context.Context) { e.workers.Loop(ctx, t, name) })
	}
	if !e.resources.Runs.StartLoops(ctx, t, func() { e.resources.Events.Touch(info.ID) }, loops...) {
		return
	}
	e.StartDeadline(ctx, t)
	// Include both open and running intents. A worker may have already claimed
	// a seed between loop startup and this check.
	if has, _ := e.resources.Intents.HasActiveIntent(info.ExplorationID); !has {
		t.Notify()
	}
}

// agentResolver consults the live task model chain on every wakeup. A missing
// agent means the task is unavailable, even if a global provider exists.
type agentResolver func(Handle) (*agent.Planner, *agent.Worker)

// loopResources are shared by ordinary planning, deadline settlement, pool workers
// and detached turns. They borrow the application's existing lifecycle.
type loopResources struct {
	Runs      *runState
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
