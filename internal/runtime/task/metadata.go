package task

import "github.com/Autumn-27/artex/common/dto"

// CommitMetadata orders name and pin changes with other task state writes.
// A missing row or a task removed during the commit leaves nothing to publish.
func (r *taskRegistry) CommitMetadata(id string, commit func() (*dto.TaskMetadata, error)) (bool, error) {
	defer r.lockStateChange()()
	metadata, err := commit()
	if err != nil || metadata == nil {
		return false, err
	}
	task := r.exact(id)
	if task == nil {
		return false, nil
	}
	task.SetMetadata(*metadata)
	return true, nil
}

// CommitCategoryChange orders persistence and publication with task metadata
// writes and reassignment. A nil category means deletion. A failed commit
// leaves live state unchanged; the component owns the Store operation.
func (r *taskRegistry) CommitCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error {
	defer r.lockStateChange()()
	category, err := commit()
	if err != nil {
		return err
	}
	r.read(func(tasks registryView) {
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
func (r *taskRegistry) CommitCategoryAssignment(categoryID *int64, commit func() ([]string, string, error)) error {
	defer r.lockStateChange()()
	ids, name, err := commit()
	if err != nil {
		return err
	}
	var handles []Handle
	r.read(func(tasks registryView) {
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

// CommitCompanyDeletion orders persistence and live association publication with
// task creation. The component supplies the Store operation; this runtime owns
// the shared lock and publishes only after that operation succeeds.
func (r *taskRegistry) CommitCompanyDeletion(id int64, commit func() (int64, error)) (int64, error) {
	defer r.lockCompanyChange()()
	assetsDeleted, err := commit()
	if err != nil {
		return 0, err
	}
	r.write(func(tasks registryWriter) {
		for _, task := range tasks.List() {
			task.UpdateCompanyIDs(func(ids []int64) []int64 {
				remaining := make([]int64, 0, len(ids))
				for _, companyID := range ids {
					if companyID != id {
						remaining = append(remaining, companyID)
					}
				}
				return remaining
			})
		}
	})
	return assetsDeleted, nil
}
