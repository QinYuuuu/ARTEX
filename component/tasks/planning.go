package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *service) PrepareGoal(ctx context.Context, id, action string) (func(), error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return nil, err
	}
	release, ok := s.engine.BeginOperation(id)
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
	expID, err := s.nodeExplorationID(id)
	if err != nil {
		return nil, err
	}
	nodes, err := s.nodes.ListByKind(expID, db.KindGoal, 10000)
	if err != nil {
		return nil, err
	}
	goals := make([]dto.Goal, 0, len(nodes))
	for _, node := range nodes {
		goals = append(goals, goalDTO(node))
	}
	return goals, nil
}

func (s *service) AddGoal(ctx context.Context, id string, in dto.GoalInput) (dto.Goal, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return dto.Goal{}, apperrors.New(apperrors.Invalid, "目标内容不能为空")
	}
	expID, publish, ok := s.scheduler.GoalAdditionTarget(id)
	if !ok {
		return dto.Goal{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	if err := s.requireNodes(); err != nil {
		return dto.Goal{}, err
	}
	payload := map[string]any{"text": text}
	if class := strings.TrimSpace(in.VulnClass); class != "" {
		payload["vulnclass"] = class
	}
	gid, err := s.nodes.AddGoal(expID, payload, "human")
	if err != nil {
		return dto.Goal{}, err
	}
	// Linking is best effort. Legacy explorations may have no origin fact.
	if origin, _ := s.nodes.OriginFactID(expID); origin > 0 && gid > 0 {
		_ = s.edges.Link(expID, origin, db.RelSpawns, gid)
	}
	publish(text)
	node, _ := s.nodes.GetNode(expID, gid)
	if node == nil {
		return dto.Goal{}, errors.New("目标写入后读取失败")
	}
	return goalDTO(node), nil
}

func (s *service) EditGoal(ctx context.Context, id string, gid int64, in dto.GoalInput) (dto.Goal, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return dto.Goal{}, apperrors.New(apperrors.Invalid, "目标内容不能为空")
	}
	expID, publish, ok := s.scheduler.GoalEditTarget(id)
	if !ok {
		return dto.Goal{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	oldText, err := s.goalForMutation(expID, gid)
	if err != nil {
		return dto.Goal{}, err
	}
	if err := s.nodes.UpdateGoalPayload(expID, gid, text, strings.TrimSpace(in.VulnClass)); err != nil {
		return dto.Goal{}, err
	}
	publish(oldText, text)
	updated, _ := s.nodes.GetNode(expID, gid)
	if updated == nil {
		return dto.Goal{}, errors.New("目标更新后读取失败")
	}
	return goalDTO(updated), nil
}

func (s *service) DeleteGoal(ctx context.Context, id string, gid int64) error {
	expID, notify, ok := s.scheduler.GoalDeletionTarget(id)
	if !ok {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	text, err := s.goalForMutation(expID, gid)
	if err != nil {
		return err
	}
	if err := s.nodes.DeleteGoal(expID, gid); err != nil {
		return err
	}
	notify(text)
	return nil
}

func (s *service) goalForMutation(expID, gid int64) (string, error) {
	if err := s.requireNodes(); err != nil {
		return "", err
	}
	node, err := s.nodes.GetNode(expID, gid)
	if err != nil {
		return "", err
	}
	if node == nil || node.Kind != db.KindGoal {
		return "", apperrors.New(apperrors.NotFound, "目标不存在")
	}
	return goalDTO(node).Text, nil
}

func goalDTO(n *db.Node) dto.Goal {
	var payload dto.GoalInput
	_ = json.Unmarshal(n.Payload, &payload)
	return dto.Goal{
		ID:        strconv.FormatInt(n.ID, 10),
		Text:      payload.Text,
		VulnClass: payload.VulnClass,
		State:     n.State,
		Origin:    n.Origin,
		TS:        n.CreatedAt.Format(time.RFC3339),
	}
}
