package server

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/taskruntime"
)

// commitTaskCategoryChange borrows the task owner's existing critical section.
// Store operations live in the component; this owner only orders persistence
// and task-state publication with other metadata and category writes.
func (m *Manager) commitTaskCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error {
	defer m.taskRegistry().LockStateChange()()
	category, err := commit()
	if err != nil {
		return err
	}
	m.taskRegistry().Read(func(tasks taskruntime.View) {
		for _, task := range taskHandles(tasks.List()) {
			task.updateLifecycle(func(state *taskLifecycleState) {
				if state.CategoryID != nil && *state.CategoryID == id {
					if category == nil {
						state.CategoryID = nil
						state.CategoryName = ""
					} else {
						state.CategoryName = category.Name
					}
				}
			})
		}
	})
	return nil
}
