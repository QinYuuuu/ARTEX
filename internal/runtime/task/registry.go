// Package task owns the live task registry and its synchronization.
// Lifecycle operations use db.TaskStore directly and publish committed state.
package task

import "sync"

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
	readEngine Engine // Only set for bindings without execution resources.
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
