package task

import "github.com/Autumn-27/artex/common/dto"

// CommitCategoryChange orders persistence and publication with task metadata
// writes and reassignment. A nil category means deletion. A failed commit
// leaves live state unchanged; the component owns the Store operation.
func (r *Registry) CommitCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error {
	defer r.LockStateChange()()
	category, err := commit()
	if err != nil {
		return err
	}
	r.Read(func(tasks View) {
		for _, task := range tasks.List() {
			task.UpdateCategory(func(currentID *int64, name string) (*int64, string) {
				if currentID == nil || *currentID != id {
					return currentID, name
				}
				if category == nil {
					return nil, ""
				}
				return currentID, category.Name
			})
		}
	})
	return nil
}

// CommitCategoryAssignment serializes a single or batch assignment with category
// changes and task metadata writes. The commit returns only persisted task IDs
// and the category name. Resolve handles after commit, then release the registry
// read lock before updating them, preserving the assignment lock order.
func (r *Registry) CommitCategoryAssignment(categoryID *int64, commit func() ([]string, string, error)) error {
	defer r.LockStateChange()()
	ids, name, err := commit()
	if err != nil {
		return err
	}
	var handles []Handle
	r.Read(func(tasks View) {
		for _, id := range ids {
			if task := tasks.Get(id); task != nil {
				handles = append(handles, task)
			}
		}
	})
	for _, task := range handles {
		task.UpdateCategory(func(*int64, string) (*int64, string) {
			if categoryID == nil {
				return nil, name
			}
			id := *categoryID
			return &id, name
		})
	}
	return nil
}
