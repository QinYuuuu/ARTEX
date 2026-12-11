package server

import "github.com/Autumn-27/artex/internal/taskruntime"

func (t *Task) TaskID() string { return t.ID }

func (t *Task) UpdateCompanyIDs(update func([]int64) []int64) {
	t.updateLifecycle(func(state *taskLifecycleState) {
		state.CompanyIDs = update(state.CompanyIDs)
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
