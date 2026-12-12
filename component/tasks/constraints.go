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

func (s *service) PrepareConstraint(ctx context.Context, id, action string) (func(), error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return nil, err
	}
	release, ok := s.runtime.BeginOperation(id)
	if !ok {
		return nil, apperrors.New(apperrors.Conflict, "任务正在删除,无法"+constraintActionVerb(action)+"约束")
	}
	return release, nil
}

func constraintActionVerb(action string) string {
	switch action {
	case "add":
		return "新增"
	case "edit":
		return "修改"
	default:
		return "删除"
	}
}

// Recheck membership after admission and request decoding before each write.
func (s *service) constraintStore(id string) (db.ExplorationStore, error) {
	expID, ok := s.registry.ExplorationID(id)
	if !ok {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	store := s.explorations(expID)
	if store == nil {
		return nil, apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return store, nil
}

func (s *service) ListConstraints(ctx context.Context, id string) ([]dto.Constraint, error) {
	store, err := s.constraintStore(id)
	if err != nil {
		return nil, err
	}
	rows, err := store.ListConstraints()
	if err != nil {
		return nil, err
	}
	return constraintDTOs(rows), nil
}

func (s *service) AddConstraint(ctx context.Context, id string, in dto.ConstraintInput) (dto.Constraint, error) {
	text, kind, err := normalizeConstraint(in)
	if err != nil {
		return dto.Constraint{}, err
	}
	store, err := s.constraintStore(id)
	if err != nil {
		return dto.Constraint{}, err
	}
	cid, err := store.AddConstraint(kind, text, "human")
	if err != nil {
		return dto.Constraint{}, err
	}
	return dto.Constraint{ID: strconv.FormatInt(cid, 10), Kind: kind, Text: text, Origin: "human"}, nil
}

func (s *service) EditConstraint(ctx context.Context, id string, cid int64, in dto.ConstraintInput) (dto.Constraint, error) {
	text, kind, err := normalizeConstraint(in)
	if err != nil {
		return dto.Constraint{}, err
	}
	store, err := s.constraintStore(id)
	if err != nil {
		return dto.Constraint{}, err
	}
	if err := store.UpdateConstraint(cid, kind, text); err != nil {
		return dto.Constraint{}, err
	}
	return dto.Constraint{ID: strconv.FormatInt(cid, 10), Kind: kind, Text: text}, nil
}

func (s *service) DeleteConstraint(ctx context.Context, id string, cid int64) error {
	store, err := s.constraintStore(id)
	if err != nil {
		return err
	}
	return store.DeleteConstraint(cid)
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
