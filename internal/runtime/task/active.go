package task

import "github.com/Autumn-27/artex/common/dto"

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
