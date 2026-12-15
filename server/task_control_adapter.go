package server

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/activity"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// taskEngineControl exposes engine primitives to the task runtime. Ordering,
// compensation and result assembly live in the runtime and component layers.
type taskEngineControl struct{ s *TaskCoordinator }

// BeginOperation reserves an in-flight slot until the caller releases it.
func (c taskEngineControl) BeginOperation(id string) (func(), bool) {
	e := c.s.engine
	if !e.BeginTaskOperation(id) {
		return nil, false
	}
	return func() { e.EndTaskOperation(id) }, true
}

func (c taskEngineControl) Run(ctx context.Context, h taskruntime.Handle) {
	c.s.engine.Run(ctx, h)
}

func (c taskEngineControl) StopTask(id string) { c.s.engine.StopTask(id) }

func (c taskEngineControl) IsDeleting(id string) bool { return c.s.engine.IsDeleting(id) }

func (c taskEngineControl) IsPaused(id string) bool { return c.s.engine.IsPaused(id) }

func (c taskEngineControl) Settling(id string) bool { return c.s.engine.timeouts.IsSettling(id) }

func (c taskEngineControl) Pause(id string, cause taskruntime.PauseCause) {
	if cause == taskruntime.PauseByOrchestrator {
		c.s.engine.Pause(id, agent.AbortPausedByOrchestrator)
		return
	}
	c.s.engine.Pause(id, agent.AbortPausedByUser)
}

func (c taskEngineControl) Resume(h taskruntime.Handle) { c.s.engine.Resume(h) }

func (c taskEngineControl) ControlWork(ctx context.Context, intentID int64, action string) error {
	return c.s.engine.ControlWork(ctx, intentID, action)
}

func (c taskEngineControl) RunDetachedIntent(ctx context.Context, h taskruntime.Handle, intentID int64, requestID, message, agentMessage string) error {
	return c.s.engine.runDetachedIntent(ctx, h, intentID, requestID, message, agentMessage)
}

func (c taskEngineControl) CancelWorkerSide(taskID string, expID, iid int64) {
	c.s.side.CancelWorker(taskID, expID, iid)
}

func (c taskEngineControl) EmitActivity(h taskruntime.Handle, a taskruntime.Activity) dto.Activity {
	return c.s.engine.EmitActivity(h, a)
}

func (c taskEngineControl) Touch(h taskruntime.Handle) {
	if c.s.engine != nil {
		c.s.engine.events.Touch(h.TaskID())
	}
}

func (e *Engine) EmitActivity(h taskruntime.Handle, a taskruntime.Activity) dto.Activity {
	record := dto.ActivityEvent{
		IsError:  a.IsError,
		Worker:   a.Worker,
		Kind:     a.Kind,
		Summary:  a.Summary,
		Detail:   a.Detail,
		Metadata: a.Metadata,
	}
	return activity.FromEvent(e.events.Emit(h.Info(), record))
}

// taskScheduler serializes control against the shared admission lock and
// requests a concurrency re-evaluation.
type taskScheduler struct{ s *TaskCoordinator }

func (x taskScheduler) WithLock(run func() error) error {
	x.s.concMu.Lock()
	defer x.s.concMu.Unlock()
	return run()
}

func (x taskScheduler) Reconcile() {
	x.s.life.cron.Reconcile(x.s.ctx, x.s.reconcileConcurrency)
}
