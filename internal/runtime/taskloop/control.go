package taskloop

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/activity"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Reader exposes only observations to queries, admission and host tools.
type Reader struct {
	*taskruntime.Runs
	Events      *explorationruntime.Publisher
	GlobalReady func() bool
	Resolve     Resolver
}

func (r Reader) Ready() bool                  { return r.GlobalReady() }
func (r Reader) LastActivity(id string) int64 { return r.Events.LastActivity(id) }
func (r Reader) ReadyForTask(h taskruntime.Handle) bool {
	p, w := r.Resolve(h)
	return p != nil && w != nil
}

// Control gives the task registry and agents a view of the same work,
// cancellation and activity state that worker loops use.
type Control struct {
	*Workers
	*taskruntime.Runs
	*taskruntime.WorkControl
	Side *siderequest.State
}

var (
	_ taskruntime.EngineControl = Control{}
	_ taskruntime.AgentControl  = Control{}
	_ taskruntime.EngineReader  = Reader{}
)

// TaskControl shares the worker pool's operation barriers and work handles.
func (w *Workers) TaskControl(side *siderequest.State) Control {
	return Control{Workers: w, Runs: w.Runs, WorkControl: w.Control, Side: side}
}

func (c Control) Settling(id string) bool { return c.Deadlines.IsSettling(id) }

func (c Control) Pause(id string, cause taskruntime.PauseCause) {
	switch cause {
	case taskruntime.PauseOnReload:
		c.Runs.Pause(id, agent.AbortPausedOnReload)
	case taskruntime.PauseByOrchestrator:
		c.Runs.Pause(id, agent.AbortPausedByOrchestrator)
	default:
		c.Runs.Pause(id, agent.AbortPausedByUser)
	}
}

func (c Control) CancelWorkerSide(taskID string, expID, iid int64) {
	c.Side.CancelWorker(taskID, expID, iid)
}

func (c Control) Touch(h taskruntime.Handle) { c.Events.Touch(h.TaskID()) }

func (c Control) EmitActivity(h taskruntime.Handle, a taskruntime.Activity) dto.Activity {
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
