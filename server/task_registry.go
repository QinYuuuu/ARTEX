package server

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

var _ taskruntime.Handle = (*Task)(nil)

func (t *Task) TaskID() string     { return t.ID }
func (t *Task) Info() dto.TaskInfo { return t.TaskInfo }

func (t *Task) Snapshot() taskruntime.TaskSnapshot { return t.state.Snapshot(t.Info()) }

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

func (t *Task) AuditSnapshot() (dto.TaskAudit, bool) {
	g := t.Guard
	if g == nil {
		return dto.TaskAudit{}, false
	}
	return dto.TaskAudit{Entries: g.Audit(), Attributions: g.Attributions()}, true
}

func (e *Engine) ReadyForTask(handle taskruntime.Handle) bool {
	return e.ReadyFor(taskHandle(handle))
}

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
