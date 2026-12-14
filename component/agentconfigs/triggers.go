package agentconfigs

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func triggerRecord(in dto.AgentTriggerInput) (*db.AgentTrigger, error) {
	in.IntervalSec = max(0, in.IntervalSec)
	if in.IntervalSec == 0 && !in.OnFinding && !in.OnGoalMet && !in.OnTaskTimeout && !in.OnToolCall && !in.OnTaskCreate {
		return nil, apperrors.New(apperrors.Invalid, "至少选择一种触发条件(定时/发现finding/目标达成/任务超时/工具调用/任务创建)")
	}
	if in.OnToolCall && len(in.ToolNames) == 0 {
		return nil, apperrors.New(apperrors.Invalid, "工具调用触发至少选择一个工具")
	}
	return &db.AgentTrigger{Enabled: in.Enabled, IntervalSec: in.IntervalSec,
		OnFinding: in.OnFinding, OnGoalMet: in.OnGoalMet, OnTaskTimeout: in.OnTaskTimeout, OnToolCall: in.OnToolCall, OnTaskCreate: in.OnTaskCreate,
		IntervalMessage: in.IntervalMessage, FindingMessage: in.FindingMessage, GoalMessage: in.GoalMessage, TaskTimeoutMessage: in.TaskTimeoutMessage,
		ToolCallMessage: in.ToolCallMessage, TaskCreateMessage: in.TaskCreateMessage, ToolNames: in.ToolNames}, nil
}

func (s *service) ListTriggers(ctx context.Context, a dto.AgentTarget) ([]dto.AgentTrigger, error) {
	records, err := s.triggers.ListTriggersFor(a.Key)
	if err != nil {
		return nil, err
	}
	if records == nil {
		return nil, nil
	}
	out := make([]dto.AgentTrigger, len(records))
	for i, record := range records {
		out[i] = dto.AgentTrigger(*record)
	}
	return out, nil
}

func (s *service) CreateTrigger(ctx context.Context, a dto.AgentTarget, in dto.AgentTriggerInput) (dto.AgentTrigger, error) {
	if err := authorize(a, "create_trigger"); err != nil {
		return dto.AgentTrigger{}, err
	}
	record, err := triggerRecord(in)
	if err != nil {
		return dto.AgentTrigger{}, err
	}
	record.AgentKey = a.Key
	out, err := s.triggers.CreateTrigger(record)
	if err != nil {
		return dto.AgentTrigger{}, err
	}
	return dto.AgentTrigger(*out), nil
}

func (s *service) UpdateTrigger(ctx context.Context, id int64, in dto.AgentTriggerInput) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	record, err := triggerRecord(in)
	if err != nil {
		return err
	}
	record.ID = id
	return s.triggers.UpdateTrigger(record)
}

func (s *service) DeleteTrigger(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.triggers.DeleteTrigger(id)
}
