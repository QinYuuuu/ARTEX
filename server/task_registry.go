package server

import (
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (t *Task) TaskID() string           { return t.ID }
func (t *Task) TaskExplorationID() int64 { return t.ExpID }
func (t *Task) SourceIDs() []int64       { return t.lifecycleSnapshot().SourceTaskIDs }

func (t *Task) TaskCoverageEnabled() bool { return t.CoverageEnabled }

func (t *Task) AuditSnapshot() (dto.TaskAudit, bool) {
	g := t.Guard
	if g == nil {
		return dto.TaskAudit{}, false
	}
	return dto.TaskAudit{Entries: g.Audit(), Attributions: g.Attributions()}, true
}

func (t *Task) ReportSource() dto.TaskReportSource {
	return dto.TaskReportSource{Description: t.Description, Goal: t.Goal, ExplorationID: t.Store.ID()}
}

func (t *Task) ExplorationSnapshot() dto.ExplorationTask {
	return dto.ExplorationTask{
		ID:            t.ID,
		ExplorationID: t.Store.ID(),
		Description:   t.Description,
		SourceTaskIDs: t.SourceIDs(),
	}
}

func (t *Task) IsQueued() bool { return t.lifecycleSnapshot().Queued }

func (t *Task) SetMetadata(metadata dto.TaskMetadata) {
	t.updateLifecycle(func(state *taskLifecycleState) {
		state.Name = metadata.Name
		state.PinnedAt = metadata.PinnedAt
	})
}

func (t *Task) UpdateCompanyIDs(update func([]int64) []int64) {
	t.updateLifecycle(func(state *taskLifecycleState) {
		state.CompanyIDs = update(state.CompanyIDs)
	})
}

func (t *Task) UpdateCategory(update func(*int64, string) (*int64, string)) {
	t.updateLifecycle(func(state *taskLifecycleState) {
		state.CategoryID, state.CategoryName = update(state.CategoryID, state.CategoryName)
	})
}

// The registry owns membership and publication locks. This adapter keeps the
// legacy Task payload private to server until its value/handle split is complete.
func (m *Manager) taskRegistry() *taskruntime.Registry {
	m.taskRuntimeOnce.Do(func() {
		if m.taskRuntime == nil {
			m.taskRuntime = &taskruntime.Registry{}
		}
	})
	return m.taskRuntime
}

func taskHandle(handle taskruntime.Handle) *Task {
	if handle == nil {
		return nil
	}
	return handle.(*Task)
}

func taskHandles(handles []taskruntime.Handle) []*Task {
	tasks := make([]*Task, 0, len(handles))
	for _, handle := range handles {
		tasks = append(tasks, taskHandle(handle))
	}
	return tasks
}
