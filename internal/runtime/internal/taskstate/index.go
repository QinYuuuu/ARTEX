package taskstate

import (
	"cmp"
	"slices"
	"strconv"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
)

// Reader is the membership view used by host tools. Selection and publication
// remain with the registry that owns the index.
type Reader interface {
	LookupExact(string) (Handle, bool)
	Ordered() []Handle
}

// Runtime pairs a read-only membership view with its application's live state.
// It is available to runtime packages only.
type Runtime interface {
	Tasks() Reader
	ReadyForTask(Handle) bool
	Started(string) bool
	IsPaused(string) bool
	LastActivity(string) int64
}

type entries struct {
	tasks  map[string]Handle
	active string
}

// Index owns membership, the active selection and their synchronization.
// Its zero value is usable. Bindings sharing membership must share this pointer.
type Index struct {
	admissionMu sync.Mutex
	mu          sync.RWMutex
	stateMu     sync.Mutex
	companyMu   sync.Mutex
	entries     entries
}

// Exact returns the handle selected by the literal ID. Never substitute the
// active task for a missing ID in a mutation or task-scoped query.
func (r *Index) Exact(id string) Handle {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.entries.tasks[id]
}

// LookupExact never interprets the active-task alias.
func (r *Index) LookupExact(id string) (Handle, bool) {
	task := r.Exact(id)
	return task, task != nil
}

// LifecycleStatus reads the stored status while the task is still registered.
// TaskStatus separately derives the display status from the engine.
func (r *Index) LifecycleStatus(id string) string {
	var status string
	r.Read(func(tasks View) {
		if task := tasks.Get(id); task != nil {
			status = task.LifecycleState().Status
		}
	})
	return status
}

// WithAdmission serializes scheduling and removal across bindings.
func (r *Index) WithAdmission(run func()) {
	defer r.LockAdmission()()
	run()
}

func (r *Index) WithStateChange(commit func() error) error {
	defer r.LockStateChange()()
	return commit()
}

// LockAdmission serializes capacity decisions with pause and deletion across
// all views of the registry. Take it before the state-change and membership locks.
func (r *Index) LockAdmission() func() {
	r.admissionMu.Lock()
	return r.admissionMu.Unlock
}

// LockStateChange orders a database commit and the following in-memory update.
// Callers defer the returned unlock function. Acquire it before read or write.
func (r *Index) LockStateChange() func() {
	r.stateMu.Lock()
	return r.stateMu.Unlock
}

// LockCompanyChange orders task creation with company unlink publication.
// Acquire it before read or write, preserving the existing lock order.
func (r *Index) LockCompanyChange() func() {
	r.companyMu.Lock()
	return r.companyMu.Unlock
}

// View is valid only while the registry holds the membership lock.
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

// Writer publishes changes atomically during write. Do not re-enter the registry.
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

func (r *Index) Read(fn func(View)) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	fn(View{entries: &r.entries})
}

func (r *Index) Write(fn func(Writer)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn(Writer{View{entries: &r.entries}})
}

// Resolve selects one handle under a single read lock. Only callers supporting
// the active-task alias use this lookup. Exact-ID operations still use View.Get.
func (r *Index) Resolve(id string) Handle {
	var task Handle
	r.Read(func(tasks View) {
		if id == "" || id == "active" {
			task = tasks.Active()
		} else {
			task = tasks.Get(id)
		}
	})
	return task
}

// Ordered returns the same display order to the runtime and the API. Capture
// each sort key once so concurrent pin changes cannot change the comparator.
func (r *Index) Ordered() []Handle {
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

// CommitTaskLLMState publishes a committed provider chain to the live handle.
// It returns false when the task was removed while the commit was running.
func (r *Index) CommitTaskLLMState(id string, state dto.TaskLLMState) bool {
	published := false
	r.Write(func(tasks Writer) {
		if task := tasks.Get(id); task != nil {
			task.SetTaskLLMState(state)
			published = true
		}
	})
	return published
}

// PublishLifecycle applies only the committed fields while the caller holds
// the state-change lock. Membership stays fixed throughout the handle update.
func (r *Index) PublishLifecycle(id string, update func(*dto.TaskLifecycle)) {
	r.Write(func(w Writer) {
		if handle := w.Get(id); handle != nil {
			handle.UpdateLifecycle(update)
		}
	})
}

// SelectActive only selects an existing task. Clearing the selection is
// reserved for registry writers managing removal and restoration.
func (r *Index) SelectActive(id string) bool {
	if id == "" {
		return false
	}
	var selected bool
	r.Write(func(tasks Writer) { selected = tasks.SetActive(id) })
	return selected
}

// ActiveID returns an empty ID when the selected handle is no longer present.
func (r *Index) ActiveID() string {
	var id string
	r.Read(func(tasks View) {
		if task := tasks.Active(); task != nil {
			id = task.TaskID()
		}
	})
	return id
}

// Forget atomically removes a task, its source references and its selection.
// Archiving and deletion share this publication step.
func (r *Index) Forget(id string, numericID int64) {
	r.Write(func(w Writer) {
		w.Delete(id)
		remaining := w.List()
		for _, task := range remaining {
			task.RemoveSource(numericID)
		}
		if w.ActiveID() == id {
			w.SetActive("")
			if len(remaining) > 0 {
				w.SetActive(remaining[0].TaskID())
			}
		}
	})
}
