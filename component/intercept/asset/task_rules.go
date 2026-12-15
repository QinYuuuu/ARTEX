package asset

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) ListTaskRules(ctx context.Context, taskID int64) ([]dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.assets.ListTaskInterceptRules(taskID)
	if err != nil {
		return nil, err
	}
	return ruleValues(rows), nil
}

func (s *service) CreateTaskRule(ctx context.Context, taskID int64, in dto.TaskAssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeTaskRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	row, err := s.assets.CreateTaskInterceptRule(taskID, in.Action, in.Kind, in.Pattern, in.Note, in.Enabled)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	return dto.AssetInterceptRule(row), nil
}

func (s *service) UpdateTaskRule(ctx context.Context, taskID, ruleID int64, in dto.TaskAssetInterceptRuleInput) (dto.AssetInterceptRule, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetInterceptRule{}, err
	}
	in, err := NormalizeTaskRule(in)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	row, err := s.assets.UpdateTaskInterceptRule(taskID, ruleID, in.Action, in.Kind, in.Pattern, in.Note, in.Enabled)
	if err != nil {
		return dto.AssetInterceptRule{}, err
	}
	return dto.AssetInterceptRule(row), nil
}

func (s *service) DeleteTaskRule(ctx context.Context, taskID, ruleID int64) (bool, error) {
	if err := s.Ready(ctx); err != nil {
		return false, err
	}
	return s.assets.DeleteTaskInterceptRule(taskID, ruleID)
}

func (s *service) ToggleTaskRule(ctx context.Context, taskID, ruleID int64, enabled bool) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.assets.ToggleTaskInterceptRule(taskID, ruleID, enabled)
}

// NormalizeTaskRule applies the task-level action default/validation and
// reuses the shared kind/pattern normalizer.
func NormalizeTaskRule(in dto.TaskAssetInterceptRuleInput) (dto.TaskAssetInterceptRuleInput, error) {
	if in.Action == "" {
		in.Action = "block"
	}
	if in.Action != "block" && in.Action != "allow" {
		return in, apperrors.New(apperrors.Invalid, "action 必须是 block 或 allow")
	}
	v, err := NormalizeRule(dto.AssetInterceptRuleInput{
		Enabled: in.Enabled, Kind: in.Kind, Pattern: in.Pattern, Note: in.Note,
	})
	if err != nil {
		return in, err
	}
	in.Pattern = v.Pattern
	return in, nil
}
