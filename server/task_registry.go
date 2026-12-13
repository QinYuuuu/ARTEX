package server

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (t *Task) TaskID() string           { return t.ID }
func (t *Task) TaskExplorationID() int64 { return t.ExpID }
func (t *Task) SourceIDs() []int64 {
	if t == nil {
		return nil
	}
	return t.state.SnapshotLifecycle().SourceTaskIDs
}

func (t *Task) LifecycleState() taskruntime.LifecycleState {
	if t == nil {
		return taskruntime.LifecycleState{}
	}
	state := t.state.SnapshotLifecycle()
	return taskruntime.LifecycleState{
		Status:   state.Status,
		Paused:   state.Paused,
		Queued:   state.Queued,
		Terminal: db.IsTerminal(state.Status),
	}
}

func (t *Task) Lifecycle() taskruntime.Lifecycle {
	if t == nil {
		return taskruntime.Lifecycle{}
	}
	return t.state.Lifecycle()
}

func (t *Task) ApplyLifecycle(state taskruntime.Lifecycle) {
	if t != nil {
		t.state.ApplyLifecycle(state)
	}
}

func (t *Task) TaskLLMState() taskruntime.LLMState {
	return t.state.TaskLLMState()
}

func (t *Task) SetTaskLLMState(state taskruntime.LLMState) {
	t.state.SetLLMState(state)
}

func (t *Task) RemoveSource(id int64) {
	if t != nil {
		t.state.RemoveSource(id)
	}
}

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

func (t *Task) PinnedUnix() int64 {
	if t == nil {
		return 0
	}
	return t.state.SnapshotLifecycle().PinnedAt
}

func (t *Task) DisplayState() taskruntime.DisplayState {
	lifecycle := t.state.SnapshotLifecycle()
	state := taskruntime.DisplayState{Queued: lifecycle.Queued, Paused: lifecycle.Paused}
	if db.IsTerminal(lifecycle.Status) {
		state.TerminalStatus = lifecycle.Status
	}
	state.ChainExhausted = t.TaskLLMState().FailoverState == "chain_exhausted"
	return state
}

func (e *Engine) ReadyForTask(handle taskruntime.Handle) bool {
	return e.ReadyFor(taskHandle(handle))
}

func (t *Task) IsQueued() bool { return t != nil && t.state.SnapshotLifecycle().Queued }

func (t *Task) SetMetadata(metadata dto.TaskMetadata) {
	if t != nil {
		t.state.SetMetadata(metadata)
	}
}

func (t *Task) UpdateCompanyIDs(update func([]int64) []int64) {
	if t != nil {
		t.state.UpdateCompanyIDs(update)
	}
}

func (t *Task) UpdateCategory(update func(*int64, string) (*int64, string)) {
	if t != nil {
		t.state.UpdateCategory(update)
	}
}

// Only the legacy server needs the concrete task payload.
func lookupTask(registry *taskruntime.Registry, id string) (*Task, bool) {
	handle, ok := registry.LookupExact(id)
	return taskHandle(handle), ok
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
