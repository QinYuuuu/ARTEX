package task

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

// EngineReader observes the existing engine without granting execution control.
type EngineReader interface {
	Ready() bool
	ReadyForTask(Handle) bool
	Started(string) bool
	IsPaused(string) bool
	IsDeleting(string) bool
	ActiveLLMCalls(string) int64
	LastActivity(string) int64
}

// Queries pairs a registry with its application's engine. It owns no task state.
type Queries struct {
	registry *taskRegistry
	engine   EngineReader
}

func (q *Queries) Registry() Registry { return q.registry }

// Ordered returns the same display order to the runtime and the API. Capture
// each sort key once so concurrent pin changes cannot change the comparator.
func (r *taskRegistry) Ordered() []Handle {
	var tasks []Handle
	r.Read(func(v View) { tasks = v.List() })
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

func resolvedStatus(task Handle, engine EngineReader) string {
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

// Snapshot also serves task creation, which already has the new handle.
func Snapshot(task Handle, engine EngineReader) TaskSnapshot {
	status := resolvedStatus(task, engine)
	out := task.Snapshot()
	out.Status = status
	return out
}

func (q *Queries) List() []TaskSnapshot {
	tasks := q.registry.Ordered()
	out := make([]TaskSnapshot, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, Snapshot(task, q.engine))
	}
	return out
}

func (q *Queries) Get(id string) *TaskSnapshot {
	task := q.registry.exact(id)
	if task == nil {
		return nil
	}
	out := Snapshot(task, q.engine)
	return &out
}

// IsDeleting checks the engine barrier directly for an already selected ID.
func (q *Queries) IsDeleting(id string) bool {
	return q.engine != nil && q.engine.IsDeleting(id)
}

func (q *Queries) TaskStatus(id string) (string, bool) {
	task := q.registry.exact(id)
	if task == nil || q.engine == nil {
		return "", false
	}
	return resolvedStatus(task, q.engine), true
}

func (q *Queries) LastActivity(id string) int64 {
	if q.engine == nil {
		return 0
	}
	return q.engine.LastActivity(id)
}

type EngineState struct {
	LastActivity int64
	Paused       bool
	ActiveCalls  int64
	Ready        bool
	Started      bool
}

// Observation stays bound to the same task while statistics are being read.
type Observation interface {
	TaskID() string
	Info() dto.TaskInfo
	Ready() bool
	State() EngineState
}

type observation struct {
	task   Handle
	engine EngineReader
}

func (q *Queries) Ready() bool { return q.engine != nil && q.engine.Ready() }

func (q *Queries) ResolveTask(id string) (Observation, bool) {
	task := q.registry.Resolve(id)
	if task == nil {
		return nil, false
	}
	return observation{task: task, engine: q.engine}, true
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
