package server

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// taskEngineControl exposes engine primitives to the task runtime. Ordering,
// compensation and result assembly live in the runtime and component layers.
type taskEngineControl struct{ s *Server }

func (c taskEngineControl) IsDeleting(id string) bool { return c.s.engine.IsDeleting(id) }

func (c taskEngineControl) IsPaused(id string) bool { return c.s.engine.IsPaused(id) }

func (c taskEngineControl) Settling(id string) bool { return c.s.engine.isSettling(id) }

func (c taskEngineControl) Pause(id string, cause taskruntime.PauseCause) {
	if cause == taskruntime.PauseByOrchestrator {
		c.s.engine.Pause(id, agent.AbortPausedByOrchestrator)
		return
	}
	c.s.engine.Pause(id, agent.AbortPausedByUser)
}

func (c taskEngineControl) Resume(h taskruntime.Handle) { c.s.engine.Resume(taskHandle(h)) }

func (c taskEngineControl) ControlWork(ctx context.Context, intentID int64, action string) error {
	return c.s.engine.ControlWork(ctx, intentID, action)
}

func (c taskEngineControl) RunDetachedIntent(ctx context.Context, h taskruntime.Handle, intentID int64, requestID, message, agentMessage string) error {
	return c.s.engine.runDetachedIntent(ctx, taskHandle(h), intentID, requestID, message, agentMessage)
}

func (c taskEngineControl) CancelWorkerSide(taskID string, expID, iid int64) {
	c.s.cancelWorkerSide(taskID, expID, iid)
}

func (c taskEngineControl) EmitActivity(h taskruntime.Handle, a taskruntime.Activity) dto.Activity {
	record := db.Activity{
		Worker:   a.Worker,
		Kind:     a.Kind,
		Summary:  a.Summary,
		Detail:   a.Detail,
		Metadata: a.Metadata,
	}
	return activityDTO(c.s.engine.emitActivity(taskHandle(h), record))
}

// taskScheduler serializes control against the shared admission lock and
// requests a concurrency re-evaluation.
type taskScheduler struct{ s *Server }

func (x taskScheduler) WithLock(run func() error) error {
	x.s.concMu.Lock()
	defer x.s.concMu.Unlock()
	return run()
}

func (x taskScheduler) Reconcile() {
	x.s.m.cron.Reconcile(x.s.ctx, x.s.reconcileConcurrency)
}

// taskProfileResolver validates persisted profiles through the application's
// model runtime.
type taskProfileResolver struct{ s *Server }

func (r taskProfileResolver) ProfileAvailable(id int64) bool {
	_, _, ok := r.s.modelRuntime().ProviderForProfile(id)
	return ok
}
