package tasks

import (
	"context"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) PrepareGoal(ctx context.Context, id, action string) (func(), error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return nil, err
	}
	release, ok := s.runtime.BeginOperation(id)
	if !ok {
		return nil, apperrors.New(apperrors.Conflict, "任务正在删除,无法"+goalActionVerb(action)+"目标")
	}
	return release, nil
}

func goalActionVerb(action string) string {
	switch action {
	case "add":
		return "新增"
	case "edit":
		return "修改"
	default:
		return "删除"
	}
}

func (s *service) ListGoals(ctx context.Context, id string) ([]dto.Goal, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return nil, err
	}
	return s.runtime.ListGoals(id)
}

func (s *service) AddGoal(ctx context.Context, id string, in dto.GoalInput) (dto.Goal, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return dto.Goal{}, apperrors.New(apperrors.Invalid, "目标内容不能为空")
	}
	return s.runtime.AddGoal(id, text, strings.TrimSpace(in.VulnClass))
}

func (s *service) EditGoal(ctx context.Context, id string, gid int64, in dto.GoalInput) (dto.Goal, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return dto.Goal{}, apperrors.New(apperrors.Invalid, "目标内容不能为空")
	}
	return s.runtime.EditGoal(id, gid, text, strings.TrimSpace(in.VulnClass))
}

func (s *service) DeleteGoal(ctx context.Context, id string, gid int64) error {
	return s.runtime.DeleteGoal(id, gid)
}
