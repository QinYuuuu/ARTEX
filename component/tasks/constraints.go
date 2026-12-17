package tasks

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *service) constraintExplorationID(id string) (int64, error) {
	expID, ok := s.registry.ExplorationID(id)
	if !ok {
		return 0, apperrors.New(apperrors.NotFound, "task not found")
	}
	if s.constraints == nil {
		return 0, apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return expID, nil
}

func (s *service) ListConstraints(ctx context.Context, id string) ([]dto.Constraint, error) {
	expID, err := s.constraintExplorationID(id)
	if err != nil {
		return nil, err
	}
	rows, err := s.constraints.ListConstraints(expID)
	if err != nil {
		return nil, err
	}
	return constraintDTOs(rows), nil
}

func (s *service) AddConstraint(ctx context.Context, id string, in dto.ConstraintInput) (dto.Constraint, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.Constraint{}, err
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return dto.Constraint{}, apperrors.New(apperrors.Conflict, "任务正在删除,无法新增约束")
	}
	defer release()

	text, kind, err := normalizeConstraint(in)
	if err != nil {
		return dto.Constraint{}, err
	}
	expID, err := s.constraintExplorationID(id)
	if err != nil {
		return dto.Constraint{}, err
	}
	cid, err := s.constraints.AddConstraint(expID, kind, text, "human")
	if err != nil {
		return dto.Constraint{}, err
	}
	return dto.Constraint{ID: strconv.FormatInt(cid, 10), Kind: kind, Text: text, Origin: "human"}, nil
}

func (s *service) EditConstraint(ctx context.Context, id string, cid int64, in dto.ConstraintInput) (dto.Constraint, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.Constraint{}, err
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return dto.Constraint{}, apperrors.New(apperrors.Conflict, "任务正在删除,无法修改约束")
	}
	defer release()

	text, kind, err := normalizeConstraint(in)
	if err != nil {
		return dto.Constraint{}, err
	}
	expID, err := s.constraintExplorationID(id)
	if err != nil {
		return dto.Constraint{}, err
	}
	if err := s.constraints.UpdateConstraint(expID, cid, kind, text); err != nil {
		return dto.Constraint{}, err
	}
	return dto.Constraint{ID: strconv.FormatInt(cid, 10), Kind: kind, Text: text}, nil
}

func (s *service) DeleteConstraint(ctx context.Context, id string, cid int64) error {
	if err := s.CheckExists(ctx, id); err != nil {
		return err
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return apperrors.New(apperrors.Conflict, "任务正在删除,无法删除约束")
	}
	defer release()

	expID, err := s.constraintExplorationID(id)
	if err != nil {
		return err
	}
	return s.constraints.DeleteConstraint(expID, cid)
}

func normalizeConstraint(in dto.ConstraintInput) (text, kind string, err error) {
	text = strings.TrimSpace(in.Text)
	if text == "" {
		return "", "", apperrors.New(apperrors.Invalid, "约束内容不能为空")
	}
	kind = strings.TrimSpace(strings.ToLower(in.Kind))
	if kind != "allow" && kind != "deny" {
		return "", "", apperrors.New(apperrors.Invalid, "kind 必须是 allow 或 deny")
	}
	return text, kind, nil
}

func constraintDTOs(in []db.Constraint) []dto.Constraint {
	out := make([]dto.Constraint, 0, len(in))
	for _, c := range in {
		out = append(out, dto.Constraint{
			ID:     strconv.FormatInt(c.ID, 10),
			Kind:   c.Kind,
			Text:   c.Text,
			Origin: c.Origin,
			TS:     c.CreatedAt.Format(time.RFC3339),
		})
	}
	return out
}
