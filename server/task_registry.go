package server

import taskruntime "github.com/Autumn-27/artex/internal/runtime/task"

func (t *Task) TaskID() string { return t.ID }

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
