package server

import "github.com/Autumn-27/artex/common/dto"

// commitTaskCategoryChange borrows the task owner's existing critical section.
// Store operations live in the component; this owner only orders persistence
// and task-state publication with other metadata and category writes.
func (m *Manager) commitTaskCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	category, err := commit()
	if err != nil {
		return err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, task := range m.tasks {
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
	return nil
}
