package tasks

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/taskid"
)

type categoryAssignmentRuntime interface {
	CommitCategoryAssignment(*int64, func() ([]string, string, error)) error
}

// UpdateCategory moves one live task into a category (nil clears it) and
// returns the refreshed task snapshot.
func (s *service) UpdateCategory(ctx context.Context, id string, patch dto.TaskCategoryPatch) (*dto.Task, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return nil, err
	}
	if !patch.Present {
		return nil, apperrors.New(apperrors.Invalid, "category_id is required")
	}
	if patch.CategoryID != nil && *patch.CategoryID <= 0 {
		return nil, apperrors.New(apperrors.Invalid, "任务分类 id 无效")
	}
	err := s.categoryRuntime.CommitCategoryAssignment(patch.CategoryID, func() ([]string, string, error) {
		numeric, err := strconv.ParseInt(id, 10, 64)
		if err != nil || numeric <= 0 {
			return nil, "", db.ErrTaskCategoryTaskNotFound
		}
		category, err := s.categories.SetTask(ctx, numeric, patch.CategoryID)
		if err != nil {
			return nil, "", err
		}
		return []string{id}, categoryName(category), nil
	})
	if err != nil {
		return nil, taskCategoryError(err)
	}
	out := s.runtime.Get(id)
	if out == nil {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	return out, nil
}

// UpdateCategoryBatch validates ids, reports per-task errors, and applies the
// move atomically through the Store before publishing the committed IDs.
func (s *service) UpdateCategoryBatch(ctx context.Context, in dto.TaskCategoryBatchInput) (dto.TaskCategoryBatchResult, error) {
	if !in.Present {
		return dto.TaskCategoryBatchResult{}, apperrors.New(apperrors.Invalid, "category_id is required")
	}
	if in.CategoryID != nil && *in.CategoryID <= 0 {
		return dto.TaskCategoryBatchResult{}, apperrors.New(apperrors.Invalid, "任务分类 id 无效")
	}
	parsed := taskid.NormalizeBatch(in.TaskIDs)
	if len(parsed) == 0 || len(parsed) > db.MaxTaskCategoryBatchSize {
		return dto.TaskCategoryBatchResult{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("task_ids 数量必须为 1-%d", db.MaxTaskCategoryBatchSize))
	}
	items := make([]dto.TaskCategoryBatchItem, 0, len(parsed))
	pending := make([]string, 0, len(parsed))
	for _, entry := range parsed {
		item := dto.TaskCategoryBatchItem{ID: entry.ID}
		switch {
		case !entry.Valid:
			item.Error = "bad task id"
		case !s.runtime.TaskExists(entry.ID):
			item.Error = "task not found"
		default:
			pending = append(pending, entry.ID)
		}
		items = append(items, item)
	}
	var category *dto.TaskCategory
	if len(pending) > 0 {
		updated := make(map[string]bool, len(pending))
		err := s.categoryRuntime.CommitCategoryAssignment(in.CategoryID, func() ([]string, string, error) {
			numeric := make([]int64, 0, len(pending))
			for _, id := range pending {
				n, err := strconv.ParseInt(id, 10, 64)
				if err != nil || n <= 0 {
					return nil, "", db.ErrTaskCategoryTaskNotFound
				}
				numeric = append(numeric, n)
			}
			ids, moved, err := s.categories.SetTasks(ctx, numeric, in.CategoryID)
			if err != nil {
				return nil, "", err
			}
			category = taskCategoryDTO(moved)
			keys := make([]string, 0, len(ids))
			for _, id := range ids {
				key := strconv.FormatInt(id, 10)
				updated[key] = true
				keys = append(keys, key)
			}
			return keys, categoryName(moved), nil
		})
		if err != nil {
			return dto.TaskCategoryBatchResult{}, taskCategoryError(err)
		}
		for i := range items {
			if items[i].Error != "" {
				continue
			}
			if updated[items[i].ID] {
				items[i].OK = true
			} else {
				items[i].Error = "task not found"
			}
		}
	}
	return dto.TaskCategoryBatchResult{Items: items, Category: category}, nil
}

func categoryName(category *db.TaskCategory) string {
	if category == nil {
		return ""
	}
	return category.Name
}

func taskCategoryDTO(category *db.TaskCategory) *dto.TaskCategory {
	if category == nil {
		return nil
	}
	return &dto.TaskCategory{ID: category.ID, Name: category.Name, TaskCount: category.TaskCount,
		CreatedAt: category.CreatedAt, UpdatedAt: category.UpdatedAt}
}

func taskCategoryError(err error) error {
	switch {
	case errors.Is(err, db.ErrTaskCategoryInvalid):
		return apperrors.New(apperrors.Invalid, err.Error())
	case errors.Is(err, db.ErrTaskCategoryNameConflict):
		return apperrors.New(apperrors.Conflict, "分类名称已存在")
	case errors.Is(err, db.ErrTaskCategoryNotFound), errors.Is(err, db.ErrTaskCategoryTaskNotFound):
		return apperrors.New(apperrors.NotFound, err.Error())
	default:
		return err
	}
}
