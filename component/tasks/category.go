package tasks

import (
	"context"
	"errors"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/taskid"
)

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
	err := s.registry.AssignCategory(ctx, id, patch.CategoryID)
	if err != nil {
		return nil, taskCategoryError(err)
	}
	return s.snapshot(id)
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
		case !s.registry.Exists(entry.ID):
			item.Error = "task not found"
		default:
			pending = append(pending, entry.ID)
		}
		items = append(items, item)
	}
	var category *dto.TaskCategory
	if len(pending) > 0 {
		ids, moved, err := s.registry.AssignCategories(ctx, pending, in.CategoryID)
		if err != nil {
			return dto.TaskCategoryBatchResult{}, taskCategoryError(err)
		}
		category = moved
		updated := make(map[string]bool, len(ids))
		for _, id := range ids {
			updated[id] = true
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
