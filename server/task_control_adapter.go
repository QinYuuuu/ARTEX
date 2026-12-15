package server

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	"github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/runtime/taskloop"
)

// taskReader exposes only observations to queries, admission and host tools.
type taskReader struct {
	*taskruntime.Runs
	events  *explorationruntime.Publisher
	ready   func() bool
	resolve taskloop.Resolver
}

func (r taskReader) Ready() bool                  { return r.ready() }
func (r taskReader) LastActivity(id string) int64 { return r.events.LastActivity(id) }
func (r taskReader) ReadyForTask(h taskruntime.Handle) bool {
	p, w := r.resolve(h)
	return p != nil && w != nil
}

// agentControl shares the same messages, cancellations and events as workers.
type agentControl struct {
	*taskruntime.WorkControl
	events *explorationruntime.Publisher
}

func (s *Runtime) agentControl() agentControl {
	return agentControl{WorkControl: &s.work, events: &s.events}
}

type taskControl struct {
	agentControl
	*taskruntime.Runs
	*taskloop.Workers
	deadlines *taskruntime.Deadlines
	side      *siderequest.State
}

func (c taskControl) Settling(id string) bool { return c.deadlines.IsSettling(id) }

func (c taskControl) Pause(id string, cause taskruntime.PauseCause) {
	if cause == taskruntime.PauseByOrchestrator {
		c.Runs.Pause(id, agent.AbortPausedByOrchestrator)
		return
	}
	c.Runs.Pause(id, agent.AbortPausedByUser)
}

func (c taskControl) CancelWorkerSide(taskID string, expID, iid int64) {
	c.side.CancelWorker(taskID, expID, iid)
}

func (c taskControl) Touch(h taskruntime.Handle) { c.events.Touch(h.TaskID()) }

func (e agentControl) EmitActivity(h taskruntime.Handle, a taskruntime.Activity) dto.Activity {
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
