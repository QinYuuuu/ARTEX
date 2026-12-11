package server

import (
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *Server) listGoalsBinding(id string) ([]dto.Goal, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	goals, err := t.Store.ListByKind(db.KindGoal, 10000)
	if err != nil {
		return nil, err
	}
	return goalDTOs(goals), nil
}

func (s *Server) addGoalBinding(id, text, vulnclass string) (dto.Goal, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.Goal{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	payload := map[string]any{"text": text}
	if vulnclass != "" {
		payload["vulnclass"] = vulnclass
	}
	gid, err := t.Store.AddGoal(payload, "human")
	if err != nil {
		return dto.Goal{}, err
	}
	if origin, _ := t.Store.OriginFactID(); origin > 0 && gid > 0 {
		_ = t.Store.Link(origin, db.RelSpawns, gid)
	}
	t.NotifyGoal([]string{text})
	s.reviveTask(t)
	node, _ := t.Store.GetNode(gid)
	if node == nil {
		return dto.Goal{}, fmt.Errorf("目标写入后读取失败")
	}
	return goalDTO(node), nil
}

func (s *Server) editGoalBinding(id string, gid int64, text, vulnclass string) (dto.Goal, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.Goal{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	node, err := t.Store.GetNode(gid)
	if err != nil {
		return dto.Goal{}, err
	}
	if node == nil || node.Kind != db.KindGoal {
		return dto.Goal{}, apperrors.New(apperrors.NotFound, "目标不存在")
	}
	oldText := goalDTO(node).Text
	if err := t.Store.UpdateGoalPayload(gid, text, vulnclass); err != nil {
		return dto.Goal{}, err
	}
	t.NotifyGoalEdited(oldText, text)
	s.reviveTask(t)
	updated, _ := t.Store.GetNode(gid)
	if updated == nil {
		return dto.Goal{}, fmt.Errorf("目标更新后读取失败")
	}
	return goalDTO(updated), nil
}

func (s *Server) deleteGoalBinding(id string, gid int64) error {
	t, ok := s.m.Task(id)
	if !ok {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	node, err := t.Store.GetNode(gid)
	if err != nil {
		return err
	}
	if node == nil || node.Kind != db.KindGoal {
		return apperrors.New(apperrors.NotFound, "目标不存在")
	}
	text := goalDTO(node).Text
	if err := t.Store.DeleteGoal(gid); err != nil {
		return err
	}
	t.NotifyGoalDeleted(text)
	return nil
}

func (s *Server) listConstraintsBinding(id string) ([]dto.Constraint, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return nil, apperrors.New(apperrors.NotFound, "task not found")
	}
	rows, err := t.Store.ListConstraints()
	if err != nil {
		return nil, err
	}
	return constraintDTOs(rows), nil
}

func (s *Server) addConstraintBinding(id, kind, text string) (dto.Constraint, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.Constraint{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	cid, err := t.Store.AddConstraint(kind, text, "human")
	if err != nil {
		return dto.Constraint{}, err
	}
	return dto.Constraint{ID: i64s(cid), Kind: kind, Text: text, Origin: "human"}, nil
}

func (s *Server) editConstraintBinding(id string, cid int64, kind, text string) (dto.Constraint, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.Constraint{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	if err := t.Store.UpdateConstraint(cid, kind, text); err != nil {
		return dto.Constraint{}, err
	}
	return dto.Constraint{ID: i64s(cid), Kind: kind, Text: text}, nil
}

func (s *Server) deleteConstraintBinding(id string, cid int64) error {
	t, ok := s.m.Task(id)
	if !ok {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	return t.Store.DeleteConstraint(cid)
}
