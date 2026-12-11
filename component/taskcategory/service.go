// Package taskcategory owns task label validation and mutation orchestration.
package taskcategory

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacy "github.com/Autumn-27/artex/internal/compat/taskcategory"
)

type service struct {
	store   db.TaskCategoryStore
	runtime legacy.Runtime
}

var _ component.TaskCategories = (*service)(nil)

func New(cfg *config.Config) (component.TaskCategories, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	runtime, err := legacy.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{store: db.NewTaskCategoryStoreWithDB(pg), runtime: runtime}, nil
}

func categoryDTO(row *db.TaskCategory) *dto.TaskCategory {
	if row == nil {
		return nil
	}
	return &dto.TaskCategory{ID: row.ID, Name: row.Name, TaskCount: row.TaskCount, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func normalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", apperrors.New(apperrors.Invalid, "分类名称不能为空")
	}
	// Check the trimmed input before collapsing whitespace, as the HTTP API did.
	if utf8.RuneCountInString(name) > db.MaxTaskCategoryNameRunes {
		return "", apperrors.New(apperrors.Invalid, "分类名称最多 80 个字符")
	}
	return strings.Join(strings.Fields(name), " "), nil
}

func classify(err error) error {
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

func (s *service) List(ctx context.Context) ([]dto.TaskCategory, error) {
	rows, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dto.TaskCategory, 0, len(rows))
	for _, row := range rows {
		out = append(out, *categoryDTO(row))
	}
	return out, nil
}

func (s *service) Create(ctx context.Context, name string) (*dto.TaskCategory, error) {
	name, err := normalizeName(name)
	if err != nil {
		return nil, err
	}
	row, err := s.store.Create(ctx, name)
	if err != nil {
		return nil, classify(err)
	}
	return categoryDTO(row), nil
}

func (s *service) Rename(ctx context.Context, id int64, name string) (*dto.TaskCategory, error) {
	name, err := normalizeName(name)
	if err != nil {
		return nil, err
	}
	var out *dto.TaskCategory
	err = s.runtime.CommitChange(id, func() (*dto.TaskCategory, error) {
		row, err := s.store.Rename(ctx, id, name)
		if err != nil {
			return nil, classify(err)
		}
		out = categoryDTO(row)
		return out, nil
	})
	return out, err
}

func (s *service) Delete(ctx context.Context, id int64) error {
	return s.runtime.CommitChange(id, func() (*dto.TaskCategory, error) {
		deleted, err := s.store.Delete(ctx, id)
		if err != nil {
			return nil, classify(err)
		}
		if !deleted {
			return nil, apperrors.New(apperrors.NotFound, "task category not found")
		}
		return nil, nil
	})
}
