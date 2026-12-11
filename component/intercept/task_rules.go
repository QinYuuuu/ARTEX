package intercept

import (
	"context"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

type taskAssetRules struct{ store db.AssetStore }

// NewTaskAssetRules borrows the initialized pool; it creates no engine or
// background work. Task-level rules live on db.AssetStore.
func NewTaskAssetRules(cfg *config.Config) (component.TaskAssetRules, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	if pg == nil {
		return &taskAssetRules{}, nil
	}
	return &taskAssetRules{store: db.NewAssetStoreWithDB(pg)}, nil
}

func (s *taskAssetRules) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func (s *taskAssetRules) ListRules(ctx context.Context, taskID int64) ([]dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.ListTaskInterceptRules(taskID)
	if err != nil {
		return nil, err
	}
	out := make([]dto.AssetInterceptRule, 0, len(rows))
	for _, row := range rows {
		out = append(out, dto.AssetInterceptRule(row))
	}
	return out, nil
}

func (s *taskAssetRules) CreateRule(ctx context.Context, taskID int64, in dto.TaskAssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeTaskAssetRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	row, err := s.store.CreateTaskInterceptRule(taskID, in.Action, in.Kind, in.Pattern, in.Note, in.Enabled)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	return dto.AssetInterceptRule(row), nil
}

func (s *taskAssetRules) UpdateRule(ctx context.Context, taskID, ruleID int64, in dto.TaskAssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeTaskAssetRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	row, err := s.store.UpdateTaskInterceptRule(taskID, ruleID, in.Action, in.Kind, in.Pattern, in.Note, in.Enabled)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	return dto.AssetInterceptRule(row), nil
}

func (s *taskAssetRules) DeleteRule(ctx context.Context, taskID, ruleID int64) (bool, error) {
	if err := s.Ready(ctx); err != nil {
		return false, err
	}
	return s.store.DeleteTaskInterceptRule(taskID, ruleID)
}

func (s *taskAssetRules) ToggleRule(ctx context.Context, taskID, ruleID int64, enabled bool) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.store.ToggleTaskInterceptRule(taskID, ruleID, enabled)
}

// NormalizeTaskAssetRule applies the task-level action default/validation and
// reuses the shared kind/pattern normalizer.
func NormalizeTaskAssetRule(in dto.TaskAssetInterceptRuleInput) (dto.TaskAssetInterceptRuleInput, error) {
	if in.Action == "" {
		in.Action = "block"
	}
	if in.Action != "block" && in.Action != "allow" {
		return in, fmt.Errorf("action 必须是 block 或 allow")
	}
	v, err := NormalizeAssetRule(dto.AssetInterceptRuleInput{
		Enabled: in.Enabled, Kind: in.Kind, Pattern: in.Pattern, Note: in.Note,
	})
	if err != nil {
		return in, err
	}
	in.Pattern = v.Pattern
	return in, nil
}
