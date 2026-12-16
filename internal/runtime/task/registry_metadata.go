package task

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
)

// CommitMetadata orders name and pin changes with other task state writes.
// A missing row or a task removed during the commit leaves nothing to publish.
func (r *taskRegistry) CommitMetadata(id string, patch dto.TaskMetadataPatch) (bool, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return false, nil
	}
	if r.execution == nil {
		return false, errExecutionUnavailable
	}
	defer r.state().LockStateChange()()
	row, err := r.execution.Scheduler.Store.UpdateTask(n, db.TaskPatch{Name: patch.Name, Pinned: patch.Pinned})
	if err != nil || row == nil {
		return false, err
	}
	task := r.state().Exact(id)
	if task == nil {
		return false, nil
	}
	task.SetMetadata(dto.TaskMetadata{Name: row.Name, PinnedAt: dto.TaskUnixSeconds(row.PinnedAt)})
	return true, nil
}

func (r *taskRegistry) RenameCategory(ctx context.Context, id int64, name string) (*dto.TaskCategory, error) {
	if r.execution == nil || r.execution.categories == nil {
		return nil, errExecutionUnavailable
	}
	defer r.state().LockStateChange()()
	row, err := r.execution.categories.Rename(ctx, id, name)
	if err != nil {
		return nil, err
	}
	category := categoryDTO(row)
	r.publishCategory(id, category)
	return category, nil
}

func (r *taskRegistry) DeleteCategory(ctx context.Context, id int64) (bool, error) {
	if r.execution == nil || r.execution.categories == nil {
		return false, errExecutionUnavailable
	}
	defer r.state().LockStateChange()()
	deleted, err := r.execution.categories.Delete(ctx, id)
	if err == nil && deleted {
		r.publishCategory(id, nil)
	}
	return deleted, err
}

// Callers hold the state lock through persistence and publication.
func (r *taskRegistry) publishCategory(id int64, category *dto.TaskCategory) {
	r.state().Read(func(tasks taskstate.View) {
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
}

func (r *taskRegistry) AssignCategory(ctx context.Context, id string, categoryID *int64) error {
	if r.execution == nil || r.execution.categories == nil {
		return errExecutionUnavailable
	}
	defer r.state().LockStateChange()()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return db.ErrTaskCategoryTaskNotFound
	}
	row, err := r.execution.categories.SetTask(ctx, n, categoryID)
	if err != nil {
		return err
	}
	r.publishAssignment([]string{id}, categoryID, row)
	return nil
}

func (r *taskRegistry) AssignCategories(ctx context.Context, ids []string, categoryID *int64) ([]string, *dto.TaskCategory, error) {
	if r.execution == nil || r.execution.categories == nil {
		return nil, nil, errExecutionUnavailable
	}
	defer r.state().LockStateChange()()
	numeric := make([]int64, 0, len(ids))
	for _, id := range ids {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n <= 0 {
			return nil, nil, db.ErrTaskCategoryTaskNotFound
		}
		numeric = append(numeric, n)
	}
	updated, row, err := r.execution.categories.SetTasks(ctx, numeric, categoryID)
	if err != nil {
		return nil, nil, err
	}
	keys := make([]string, 0, len(updated))
	for _, id := range updated {
		keys = append(keys, strconv.FormatInt(id, 10))
	}
	r.publishAssignment(keys, categoryID, row)
	return keys, categoryDTO(row), nil
}

func categoryDTO(row *db.TaskCategory) *dto.TaskCategory {
	if row == nil {
		return nil
	}
	return &dto.TaskCategory{ID: row.ID, Name: row.Name, TaskCount: row.TaskCount,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

// Resolve only committed IDs and release the membership lock before updating
// each handle. The state lock still serializes assignments with renames.
func (r *taskRegistry) publishAssignment(ids []string, categoryID *int64, row *db.TaskCategory) {
	var name string
	if row != nil {
		name = row.Name
	}
	var handles []taskstate.Handle
	r.state().Read(func(tasks taskstate.View) {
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
}

// CommitCompanyDeletion serializes deletion and publication with task creation.
func (r *taskRegistry) CommitCompanyDeletion(id int64, deleteAssets bool) (int64, error) {
	if r.execution == nil || r.execution.companies == nil {
		return 0, errExecutionUnavailable
	}
	defer r.state().LockCompanyChange()()
	assetsDeleted, err := r.execution.companies.DeleteCompanyWithAssets(id, deleteAssets)
	if err != nil {
		return 0, err
	}
	r.state().Write(func(tasks taskstate.Writer) {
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
