// Package task owns the live task registry and its synchronization.
// Lifecycle operations use db.TaskStore directly and publish committed state.
package task

import (
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/hook"
)

// Handle identifies a live task and exposes detached values and synchronized
// state publication. Components read detached snapshots through TaskReader.
type Handle interface {
	TaskID() string
	// Info returns identity and creation-time configuration by value.
	Info() dto.TaskInfo
	// Snapshot returns detached values; handles never assemble API results.
	Snapshot() TaskSnapshot
	// LifecycleState returns the live pause/queue/terminal flags used by control.
	LifecycleState() LifecycleState
	SnapshotLifecycle() LifecycleSnapshot
	// Lifecycle returns the complete mutable lifecycle under the handle's lock.
	Lifecycle() Lifecycle
	// ApplyLifecycle publishes a committed lifecycle transition. The handle keeps
	// its own lock; inherited-scope fields are left untouched.
	ApplyLifecycle(Lifecycle)
	// TaskLLMState returns a detached provider-chain snapshot.
	TaskLLMState() LLMState
	// SetTaskLLMState publishes a committed chain; revision ordering is enforced
	// by the handle.
	SetTaskLLMState(LLMState)
	RemoveSource(int64)
	AuditSnapshot() (dto.TaskAudit, bool)
	Hooks() *hook.Registry
	Wakeups() <-chan struct{}
	DrainTriggers() []dto.TaskTriggerEvent
	NotifyDone(int64)
	NotifyFinding(int64, string)
	NotifyHint([]string)
	Notify()
	NotifyCancelled(int64, string, string)
	NotifyGoal([]string)
	NotifyGoalEdited(oldText, newText string)
	NotifyGoalDeleted(string)
	SetMetadata(dto.TaskMetadata)
	// UpdateCompanyIDs runs update under the handle's state lock. The callback
	// must not retain the input slice or re-enter the handle or registry.
	UpdateCompanyIDs(update func([]int64) []int64)
	// UpdateCategory runs update under the handle's state lock. The callback
	// must not retain the ID pointer or re-enter the handle or registry.
	UpdateCategory(update func(*int64, string) (*int64, string))
}

type entries struct {
	tasks  map[string]Handle
	active string
}

// taskRegistry shares task membership and publication locks across application
// bindings. Only the bound view holds its application's execution resources.
type taskRegistry struct {
	once      sync.Once
	data      *registryState
	execution *Execution
	engine    EngineReader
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
// readers use Queries.Get to obtain a detached snapshot.
func (r *taskRegistry) LookupExact(id string) (Handle, bool) {
	task := r.exact(id)
	return task, task != nil
}

// LifecycleStatus reads the stored status while the task is still registered.
// Queries.TaskStatus separately derives the display status from the engine.
func (r *taskRegistry) LifecycleStatus(id string) string {
	var status string
	r.Read(func(tasks View) {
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

func (r *taskRegistry) WithAdmission(run func()) {
	defer r.lockAdmission()()
	run()
}

func (r *taskRegistry) WithStateChange(commit func() error) error {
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
// Callers defer the returned unlock function. Acquire it before Read or Write.
func (r *taskRegistry) lockStateChange() func() {
	state := r.state()
	state.stateMu.Lock()
	return state.stateMu.Unlock
}

// lockCompanyChange orders task creation with company unlink publication.
// Acquire it before Read or Write, preserving the existing lock order.
func (r *taskRegistry) lockCompanyChange() func() {
	state := r.state()
	state.companyMu.Lock()
	return state.companyMu.Unlock
}

// View is valid only during its Read/Write callback. Handles have their own
// synchronization; callers may retain handles but must not retain the view.
type View struct{ entries *entries }

func (v View) Get(id string) Handle { return v.entries.tasks[id] }
func (v View) ActiveID() string     { return v.entries.active }
func (v View) Active() Handle       { return v.Get(v.ActiveID()) }

// List returns a new slice; changing it cannot mutate registry membership.
func (v View) List() []Handle {
	items := make([]Handle, 0, len(v.entries.tasks))
	for _, task := range v.entries.tasks {
		items = append(items, task)
	}
	return items
}

// Writer is valid only during Write. Callbacks must not re-enter the registry.
// Domain operations can publish several changes atomically without exposing
// the map or its mutex to their callers.
type Writer struct{ View }

func (w Writer) Put(task Handle) {
	if w.entries.tasks == nil {
		w.entries.tasks = make(map[string]Handle)
	}
	w.entries.tasks[task.TaskID()] = task
}
func (w Writer) Delete(id string) { delete(w.entries.tasks, id) }
func (w Writer) SetActive(id string) bool {
	if id != "" && w.Get(id) == nil {
		return false
	}
	w.entries.active = id
	return true
}

func (r *taskRegistry) Read(read func(View)) {
	state := r.state()
	state.mu.RLock()
	defer state.mu.RUnlock()
	read(View{entries: &state.entries})
}

func (r *taskRegistry) Write(write func(Writer)) {
	state := r.state()
	state.mu.Lock()
	defer state.mu.Unlock()
	write(Writer{View{entries: &state.entries}})
}
