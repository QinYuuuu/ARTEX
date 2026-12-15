package task

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/internal/runtime/siderequest"
)

// initEngine shares one set of barriers and counters with the scheduler.
func (s *scheduler) initEngine(cfg ExecutionConfig) {
	shared := &loopResources{
		runState: s.Runs, Deadlines: s.Deadlines, Events: s.Events, Intents: cfg.Intents, Resolve: cfg.Agents.ResolveTaskAgents,
	}
	s.engine = &engine{
		planner:  &planner{loopResources: shared, Store: s.Store},
		workers:  &workers{loopResources: shared, workControl: &workControl{}, RetryRules: cfg.Models.WorkerRetryRules},
		settings: s.Settings, side: cfg.Side, globalReady: cfg.Models.Ready,
	}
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
