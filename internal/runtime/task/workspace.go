package task

import (
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
)

// AuditSnapshot selects the task once and releases the registry lock before
// the handle copies its audit entries and attribution counts.
func (r *Registry) AuditSnapshot(id string) (dto.TaskAudit, bool) {
	task := r.Resolve(id)
	if task == nil {
		return dto.TaskAudit{}, false
	}
	return task.AuditSnapshot()
}

// WorkContext snapshots immutable task fields without resolving engine status.
func (r *Registry) WorkContext(id string) (dto.TaskWorkContext, bool) {
	task := r.exact(id)
	if task == nil {
		return dto.TaskWorkContext{}, false
	}
	numeric, _ := strconv.ParseInt(task.TaskID(), 10, 64)
	return dto.TaskWorkContext{
		ID: numeric, ExplorationID: task.TaskExplorationID(),
		CoverageEnabled: task.TaskCoverageEnabled(),
	}, true
}

// Notify looks up the handle after a successful write and releases the
// registry lock before waking it. A task removed during the write is skipped.
func (r *Registry) Notify(id string) {
	if task := r.exact(id); task != nil {
		task.Notify()
	}
}
