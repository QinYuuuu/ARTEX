// Package task owns the live task registry and its synchronization.
// Lifecycle operations use db.TaskStore directly and publish committed state.
package task

import (
	"cmp"
	"slices"
	"strconv"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
)

type entries struct {
	tasks  map[string]Handle
	active string
}

// taskRegistry shares task membership and publication locks across application
// bindings. Only the bound view holds its application's execution resources.
type taskRegistry struct {
	once       sync.Once
	data       *registryState
	execution  *execution
	readEngine *engine // Only set for bindings without execution resources.
}

type registryState struct {
	admissionMu sync.Mutex
	mu          sync.RWMutex
	stateMu     sync.Mutex
	companyMu   sync.Mutex
	entries     entries
}

// Keep the zero value usable, even when first accessed concurrently.
func (r *taskRegistry) state() *registryState {
	r.once.Do(func() {
		if r.data == nil {
			r.data = &registryState{}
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

// exact returns the handle selected by the literal ID. Never substitute the
// active task for a missing ID in a mutation or task-scoped query.
func (r *taskRegistry) exact(id string) Handle {
	state := r.state()
	state.mu.RLock()
	defer state.mu.RUnlock()
	return state.entries.tasks[id]
}

// LookupExact is for runtime callers that need the live handle. Component
// readers use Registry.Get to obtain a detached snapshot.
func (r *taskRegistry) LookupExact(id string) (Handle, bool) {
	task := r.exact(id)
	return task, task != nil
}

// LifecycleStatus reads the stored status while the task is still registered.
// TaskStatus separately derives the display status from the engine.
func (r *taskRegistry) LifecycleStatus(id string) string {
	var status string
	r.read(func(tasks registryView) {
		if task := tasks.Get(id); task != nil {
			status = task.LifecycleState().Status
		}
	})
	return status
}

func (r *taskRegistry) Exists(id string) bool { return r.exact(id) != nil }

// TaskSources reads the exact task after releasing the membership lock.
// Unloaded tasks have no live ordering hints. The Store decides eligibility.
func (r *taskRegistry) TaskSources(id string) []int64 {
	task := r.exact(id)
	if task == nil {
		return nil
	}
	return task.Snapshot().Lifecycle.SourceTaskIDs
}

// ExplorationID resolves only exact task IDs. Return the immutable value so
// callers never need to hold a registry lock during storage operations.
func (r *taskRegistry) ExplorationID(id string) (int64, bool) {
	task := r.exact(id)
	if task == nil {
		return 0, false
	}
	return task.Info().ExplorationID, true
}

func (r *taskRegistry) withAdmission(run func()) {
	defer r.lockAdmission()()
	run()
}

func (r *taskRegistry) withStateChange(commit func() error) error {
	defer r.lockStateChange()()
	return commit()
}

// lockAdmission serializes capacity decisions with pause and deletion across
// all views of the registry. Take it before the state-change and membership locks.
func (r *taskRegistry) lockAdmission() func() {
	state := r.state()
	state.admissionMu.Lock()
	return state.admissionMu.Unlock
}

// lockStateChange orders a database commit and the following in-memory update.
// Callers defer the returned unlock function. Acquire it before read or write.
func (r *taskRegistry) lockStateChange() func() {
	state := r.state()
	state.stateMu.Lock()
	return state.stateMu.Unlock
}

// lockCompanyChange orders task creation with company unlink publication.
// Acquire it before read or write, preserving the existing lock order.
func (r *taskRegistry) lockCompanyChange() func() {
	state := r.state()
	state.companyMu.Lock()
	return state.companyMu.Unlock
}

// registryView is valid only while the registry holds the membership lock.
type registryView struct{ entries *entries }

func (v registryView) Get(id string) Handle { return v.entries.tasks[id] }
func (v registryView) ActiveID() string     { return v.entries.active }
func (v registryView) Active() Handle       { return v.Get(v.ActiveID()) }

// List returns a new slice; changing it cannot mutate registry membership.
func (v registryView) List() []Handle {
	items := make([]Handle, 0, len(v.entries.tasks))
	for _, task := range v.entries.tasks {
		items = append(items, task)
	}
	return items
}

// registryWriter publishes changes atomically during write. Do not re-enter the registry.
type registryWriter struct{ registryView }

func (w registryWriter) Put(task Handle) {
	if w.entries.tasks == nil {
		w.entries.tasks = make(map[string]Handle)
	}
	w.entries.tasks[task.TaskID()] = task
}
func (w registryWriter) Delete(id string) { delete(w.entries.tasks, id) }
func (w registryWriter) SetActive(id string) bool {
	if id != "" && w.Get(id) == nil {
		return false
	}
	w.entries.active = id
	return true
}

func (r *taskRegistry) read(fn func(registryView)) {
	state := r.state()
	state.mu.RLock()
	defer state.mu.RUnlock()
	fn(registryView{entries: &state.entries})
}

func (r *taskRegistry) write(fn func(registryWriter)) {
	state := r.state()
	state.mu.Lock()
	defer state.mu.Unlock()
	fn(registryWriter{registryView{entries: &state.entries}})
}

// Resolve selects one handle under a single read lock. Only callers supporting
// the active-task alias use this lookup. Exact-ID operations still use registryView.Get.
func (r *taskRegistry) Resolve(id string) Handle {
	var task Handle
	r.read(func(tasks registryView) {
		if id == "" || id == "active" {
			task = tasks.Active()
		} else {
			task = tasks.Get(id)
		}
	})
	return task
}

// NotifyActive releases the registry lock before waking the selected task.
func (r *taskRegistry) NotifyActive() {
	if task := r.Resolve("active"); task != nil {
		task.Notify()
	}
}

// ReportSource keeps the original selection if the active task changes while
// the report is being built. No registry lock is held while reading the handle.
func (r *taskRegistry) ReportSource(id string) (dto.TaskReportSource, bool) {
	task := r.Resolve(id)
	if task == nil {
		return dto.TaskReportSource{}, false
	}
	info := task.Info()
	return dto.TaskReportSource{Description: info.Description, Goal: info.Goal, ExplorationID: info.ExplorationID}, true
}

// ResolveExplorationTask selects once and releases the registry lock before
// taking the selected task's lifecycle snapshot.
func (r *taskRegistry) ResolveExplorationTask(id string) (dto.ExplorationTask, bool) {
	task := r.Resolve(id)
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
	task := r.Resolve(id)
	if task == nil {
		return dto.TaskAudit{}, false
	}
	return task.AuditSnapshot()
}

// SelectActive only selects an existing task. Clearing the selection is
// reserved for registry writers managing removal and restoration.
func (r *taskRegistry) SelectActive(id string) bool {
	if id == "" {
		return false
	}
	var selected bool
	r.write(func(tasks registryWriter) { selected = tasks.SetActive(id) })
	return selected
}

// ActiveID returns an empty ID when the selected handle is no longer present.
func (r *taskRegistry) ActiveID() string {
	var id string
	r.read(func(tasks registryView) {
		if task := tasks.Active(); task != nil {
			id = task.TaskID()
		}
	})
	return id
}

// TaskQueued looks up the handle again after selection. Release the registry
// lock before taking the handle's lifecycle lock.
func (r *taskRegistry) TaskQueued(id string) (queued, exists bool) {
	task := r.exact(id)
	if task == nil {
		return false, false
	}
	return task.LifecycleState().Queued, true
}

// Query-only bindings may observe an engine without granting execution access.
func (r *taskRegistry) queryEngine() *engine {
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

func resolvedStatus(task Handle, engine *engine) string {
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
func snapshot(task Handle, engine *engine) TaskSnapshot {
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

// OrderedIDs snapshots task membership without resolving agents or exposing
// live handles to a component.
func (r *taskRegistry) OrderedIDs() []string {
	tasks := r.Ordered()
	ids := make([]string, len(tasks))
	for i, task := range tasks {
		ids[i] = task.TaskID()
	}
	return ids
}

// LLMRecoveryTarget observes the revision accepted by the live task. A
// concurrent manual switch may already have superseded the row just loaded.
func (r *taskRegistry) LLMRecoveryTarget(id string) (int64, LLMState, bool) {
	task := r.exact(id)
	if task == nil || task.LifecycleState().Terminal {
		return 0, LLMState{}, false
	}
	return task.Info().ExplorationID, task.TaskLLMState(), true
}

// TaskLLMState reads the live provider chain for one exact task.
func (r *taskRegistry) TaskLLMState(id string) (LLMState, bool) {
	task := r.exact(id)
	if task == nil {
		return LLMState{}, false
	}
	return task.TaskLLMState(), true
}

// WorkContext snapshots immutable task fields without resolving engine status.
func (r *taskRegistry) WorkContext(id string) (dto.TaskWorkContext, bool) {
	task := r.exact(id)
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
	task   Handle
	engine *engine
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
