package task

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

// Query-only bindings may observe an engine without granting execution access.
func (r *taskRegistry) queryEngine() Engine {
	if r.execution != nil {
		return r.execution.Engine
	}
	return r.readEngine
}

// Ordered returns the same display order to the runtime and the API. Capture
// each sort key once so concurrent pin changes cannot change the comparator.
func (r *taskRegistry) Ordered() []Handle {
	var tasks []Handle
	r.read(func(v registryView) { tasks = v.List() })
	type item struct {
		task    Handle
		pin, id int64
	}
	items := make([]item, len(tasks))
	for i, task := range tasks {
		id, _ := strconv.ParseInt(task.TaskID(), 10, 64)
		items[i] = item{task, task.Snapshot().Lifecycle.PinnedAt, id}
	}
	slices.SortFunc(items, func(a, b item) int {
		return cmp.Or(cmp.Compare(b.pin, a.pin), cmp.Compare(b.id, a.id))
	})
	for i, item := range items {
		tasks[i] = item.task
	}
	return tasks
}

func resolvedStatus(task Handle, engine Engine) string {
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
func snapshot(task Handle, engine Engine) TaskSnapshot {
	status := resolvedStatus(task, engine)
	out := task.Snapshot()
	out.Status = status
	return out
}

func (r *taskRegistry) List() []TaskSnapshot {
	tasks := r.Ordered()
	engine := r.queryEngine()
	out := make([]TaskSnapshot, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, snapshot(task, engine))
	}
	return out
}

func (r *taskRegistry) Get(id string) *TaskSnapshot {
	task := r.exact(id)
	if task == nil {
		return nil
	}
	out := snapshot(task, r.queryEngine())
	return &out
}

// IsDeleting checks the engine barrier directly for an already selected ID.
func (r *taskRegistry) IsDeleting(id string) bool {
	engine := r.queryEngine()
	return engine != nil && engine.IsDeleting(id)
}

func (r *taskRegistry) TaskStatus(id string) (string, bool) {
	task := r.exact(id)
	engine := r.queryEngine()
	if task == nil || engine == nil {
		return "", false
	}
	return resolvedStatus(task, engine), true
}

func (r *taskRegistry) LastActivity(id string) int64 {
	engine := r.queryEngine()
	if engine == nil {
		return 0
	}
	return engine.LastActivity(id)
}

type EngineState struct {
	LastActivity int64
	Paused       bool
	ActiveCalls  int64
	Ready        bool
	Started      bool
}

type observation struct {
	task   Handle
	engine Engine
}

func (r *taskRegistry) Ready() bool {
	engine := r.queryEngine()
	return engine != nil && engine.Ready()
}

func (r *taskRegistry) ResolveTask(id string) (Observation, bool) {
	task := r.Resolve(id)
	if task == nil {
		return nil, false
	}
	return observation{task: task, engine: r.queryEngine()}, true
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
