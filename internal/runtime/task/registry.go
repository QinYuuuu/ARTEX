// Package task owns the live task registry and its synchronization.
// It has no dependency on HTTP, persistence, or the legacy server package.
package task

import "sync"

// Handle identifies a live task and exposes synchronized state publication.
// The legacy server retains its task payload during migration.
type Handle interface {
	TaskID() string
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

// Registry owns both the handles and the locks protecting their publication.
// The zero value is usable for an isolated application or test fixture.
type Registry struct {
	mu        sync.RWMutex
	stateMu   sync.Mutex
	companyMu sync.Mutex
	entries   entries
}

var shared Registry

// Get returns the process registry without resetting any live state.
func Get() *Registry { return &shared }

// LockStateChange orders a database commit and the following in-memory update.
// Callers defer the returned unlock function. Acquire it before Read or Write.
func (r *Registry) LockStateChange() func() {
	r.stateMu.Lock()
	return r.stateMu.Unlock
}

// LockCompanyChange orders task creation with company unlink publication.
// Acquire it before Read or Write, preserving the existing lock order.
func (r *Registry) LockCompanyChange() func() {
	r.companyMu.Lock()
	return r.companyMu.Unlock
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

func (r *Registry) Read(read func(View)) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	read(View{entries: &r.entries})
}

func (r *Registry) Write(write func(Writer)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	write(Writer{View{entries: &r.entries}})
}
