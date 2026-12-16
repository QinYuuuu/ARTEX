// Package task coordinates task queries, scheduling and execution.
// Lifecycle operations use db.TaskStore directly and publish committed state.
package task

import (
	"strconv"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
)

// taskRegistry shares task membership and publication locks across application
// bindings. Only the bound view holds its application's execution resources.
type taskRegistry struct {
	once       sync.Once
	data       *taskstate.Index
	execution  *execution
	readEngine *engine // Optional for queries, independent of execution permissions.
}

// Keep the zero value usable, even when first accessed concurrently.
func (r *taskRegistry) state() *taskstate.Index {
	r.once.Do(func() {
		if r.data == nil {
			r.data = &taskstate.Index{}
		}
	})
	return r.data
}

var shared taskRegistry

// Get returns the process registry without resetting any live state.
func Get() Registry { return &shared }

// NewRegistry creates an isolated registry. Application startup uses Get to
// share task membership and locks across bindings.
func NewRegistry() Registry { return &taskRegistry{} }

func (r *taskRegistry) Exists(id string) bool { return r.state().Exact(id) != nil }

// TaskSources reads the exact task after releasing the membership lock.
// Unloaded tasks have no live ordering hints. The Store decides eligibility.
func (r *taskRegistry) TaskSources(id string) []int64 {
	task := r.state().Exact(id)
	if task == nil {
		return nil
	}
	return task.Snapshot().Lifecycle.SourceTaskIDs
}

// ExplorationID resolves only exact task IDs. Return the immutable value so
// callers never need to hold a registry lock during storage operations.
func (r *taskRegistry) ExplorationID(id string) (int64, bool) {
	task := r.state().Exact(id)
	if task == nil {
		return 0, false
	}
	return task.Info().ExplorationID, true
}

// NotifyActive releases the registry lock before waking the selected task.
func (r *taskRegistry) NotifyActive() {
	if task := r.state().Resolve("active"); task != nil {
		task.Notify()
	}
}

// ReportSource keeps the original selection if the active task changes while
// the report is being built. No registry lock is held while reading the handle.
func (r *taskRegistry) ReportSource(id string) (dto.TaskReportSource, bool) {
	task := r.state().Resolve(id)
	if task == nil {
		return dto.TaskReportSource{}, false
	}
	info := task.Info()
	return dto.TaskReportSource{Description: info.Description, Goal: info.Goal, ExplorationID: info.ExplorationID}, true
}

// ResolveExplorationTask selects once and releases the registry lock before
// taking the selected task's lifecycle snapshot.
func (r *taskRegistry) ResolveExplorationTask(id string) (dto.ExplorationTask, bool) {
	task := r.state().Resolve(id)
	if task == nil {
		return dto.ExplorationTask{}, false
	}
	snapshot := task.Snapshot()
	return dto.ExplorationTask{
		ID: snapshot.Info.ID, ExplorationID: snapshot.Info.ExplorationID,
		Description: snapshot.Info.Description, SourceTaskIDs: snapshot.Lifecycle.SourceTaskIDs,
	}, true
}

// AuditSnapshot selects the task once and releases the registry lock before
// the handle copies its audit entries and attribution counts.
func (r *taskRegistry) AuditSnapshot(id string) (dto.TaskAudit, bool) {
	task := r.state().Resolve(id)
	if task == nil {
		return dto.TaskAudit{}, false
	}
	return task.AuditSnapshot()
}

func (r *taskRegistry) SelectActive(id string) bool { return r.state().SelectActive(id) }
func (r *taskRegistry) ActiveID() string            { return r.state().ActiveID() }

// TaskQueued looks up the handle again after selection. Release the registry
// lock before taking the handle's lifecycle lock.
func (r *taskRegistry) TaskQueued(id string) (queued, exists bool) {
	task := r.state().Exact(id)
	if task == nil {
		return false, false
	}
	return task.LifecycleState().Queued, true
}

func resolvedStatus(task taskstate.Handle, engine *engine) string {
	state := task.LifecycleState()
	chainExhausted := task.TaskLLMState().FailoverState == "chain_exhausted"
	id := task.TaskID()
	switch {
	case state.Terminal:
		return state.Status
	case state.Queued:
		return "queued"
	case state.Paused || (engine != nil && engine.IsPaused(id)):
		return "paused"
	case engine == nil:
		return "created"
	case chainExhausted && engine.Started(id):
		// An exhausted chain does not end an already started task.
		return "running"
	case engine.ReadyForTask(task) && engine.Started(id):
		return "running"
	default:
		return "created"
	}
}

// snapshot also serves task creation, which already has the new handle.
func snapshot(task taskstate.Handle, engine *engine) TaskSnapshot {
	status := resolvedStatus(task, engine)
	out := task.Snapshot()
	out.Status = status
	return out
}

func (r *taskRegistry) List() []TaskSnapshot {
	tasks := r.state().Ordered()
	engine := r.readEngine
	out := make([]TaskSnapshot, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, snapshot(task, engine))
	}
	return out
}

func (r *taskRegistry) Get(id string) *TaskSnapshot {
	task := r.state().Exact(id)
	if task == nil {
		return nil
	}
	out := snapshot(task, r.readEngine)
	return &out
}

// IsDeleting checks the engine barrier directly for an already selected ID.
func (r *taskRegistry) IsDeleting(id string) bool {
	engine := r.readEngine
	return engine != nil && engine.IsDeleting(id)
}

func (r *taskRegistry) TaskStatus(id string) (string, bool) {
	task := r.state().Exact(id)
	engine := r.readEngine
	if task == nil || engine == nil {
		return "", false
	}
	return resolvedStatus(task, engine), true
}

func (r *taskRegistry) LastActivity(id string) int64 {
	engine := r.readEngine
	if engine == nil {
		return 0
	}
	return engine.LastActivity(id)
}

// TaskLLMState reads the live provider chain for one exact task.
func (r *taskRegistry) TaskLLMState(id string) (LLMState, bool) {
	task := r.state().Exact(id)
	if task == nil {
		return LLMState{}, false
	}
	return task.TaskLLMState(), true
}

// WorkContext snapshots immutable task fields without resolving engine status.
func (r *taskRegistry) WorkContext(id string) (dto.TaskWorkContext, bool) {
	task := r.state().Exact(id)
	if task == nil {
		return dto.TaskWorkContext{}, false
	}
	info := task.Info()
	numeric, _ := strconv.ParseInt(task.TaskID(), 10, 64)
	return dto.TaskWorkContext{
		ID: numeric, ExplorationID: info.ExplorationID,
		CoverageEnabled: info.CoverageEnabled,
	}, true
}

type EngineState struct {
	LastActivity int64
	Paused       bool
	ActiveCalls  int64
	Ready        bool
	Started      bool
}

type observation struct {
	task   taskstate.Handle
	engine *engine
}

func (r *taskRegistry) Ready() bool {
	engine := r.readEngine
	return engine != nil && engine.Ready()
}

func (r *taskRegistry) ResolveTask(id string) (Observation, bool) {
	task := r.state().Resolve(id)
	if task == nil {
		return nil, false
	}
	return observation{task: task, engine: r.readEngine}, true
}

// TaskID reads identity without collecting report data or accessing storage.
func (o observation) TaskID() string { return o.task.TaskID() }

func (o observation) Info() dto.TaskInfo {
	return o.task.Info()
}

func (o observation) Ready() bool {
	return o.engine != nil && o.engine.ReadyForTask(o.task)
}

func (o observation) State() EngineState {
	if o.engine == nil {
		return EngineState{}
	}
	id := o.task.TaskID()
	return EngineState{
		LastActivity: o.engine.LastActivity(id),
		Paused:       o.engine.IsPaused(id),
		ActiveCalls:  o.engine.ActiveLLMCalls(id),
		Ready:        o.Ready(),
		Started:      o.engine.Started(id),
	}
}
