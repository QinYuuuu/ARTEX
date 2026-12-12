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

// GoalAdditionTarget captures the task before the write. Publish a single
// goal event before resuming the task, even if the active selection changed.
func (r *Registry) GoalAdditionTarget(id string) (explorationID int64, publish func(text string), ok bool) {
	task := r.exact(id)
	if task == nil || r.execution == nil {
		return 0, nil, false
	}
	admission := r.execution.Admission
	return task.TaskExplorationID(), func(text string) {
		task.NotifyGoal([]string{text})
		admission.Revive(task)
	}, true
}

// GoalEditTarget keeps notification and admission on the original task even
// if the registry changes during the write. Publish only after a successful edit.
func (r *Registry) GoalEditTarget(id string) (explorationID int64, publish func(oldText, newText string), ok bool) {
	task := r.exact(id)
	if task == nil || r.execution == nil {
		return 0, nil, false
	}
	admission := r.execution.Admission
	return task.TaskExplorationID(), func(oldText, newText string) {
		task.NotifyGoalEdited(oldText, newText)
		admission.Revive(task)
	}, true
}

// GoalDeletionTarget binds the exploration and post-delete notification to
// the same task. The caller holds the operation slot through notification.
func (r *Registry) GoalDeletionTarget(id string) (explorationID int64, notify func(string), ok bool) {
	task := r.exact(id)
	if task == nil {
		return 0, nil, false
	}
	return task.TaskExplorationID(), task.NotifyGoalDeleted, true
}

// Notify looks up the handle after a successful write and releases the
// registry lock before waking it. A task removed during the write is skipped.
func (r *Registry) Notify(id string) {
	if task := r.exact(id); task != nil {
		task.Notify()
	}
}
