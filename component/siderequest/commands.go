package siderequest

import (
	"context"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/internal/requestid"
)

func (s *service) Clear(ctx context.Context, p dto.SideQuestionParent) error {
	if s.store == nil || s.runs == nil {
		return apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	return s.runs.Clear(ctx, p)
}

func (s *service) Submit(ctx context.Context, prepared dto.SideRequestContext, in dto.SideRequestInput, expand func(string) (string, error)) (dto.SideRequestSubmission, error) {
	out := dto.SideRequestSubmission{}
	if s.store == nil || s.runs == nil {
		return out, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	reservation, err := s.runs.Reserve()
	if err != nil {
		return out, err
	}
	// Abort only releases an unconsumed reservation (including idempotent reuse).
	defer reservation.Abort()
	p, snap := prepared.Parent, prepared.Snapshot
	key := p.Key()
	in.Question = strings.TrimSpace(in.Question)
	if in.Question == "" || len([]rune(in.Question)) > 4000 || !requestid.Valid(in.ClientID) {
		return out, apperrors.New(apperrors.Invalid, "问题须为 1–4000 字符，并提供有效请求 ID")
	}

	if p.TaskID > 0 && s.registry.IsDeleting(strconv.FormatInt(p.TaskID, 10)) {
		return out, apperrors.New(apperrors.Conflict, "任务正在归档或删除")
	}
	if existing, err := s.store.Existing(ctx, key, in.ClientID); err != nil {
		return out, err
	} else if existing != nil {
		if existing.Question != in.Question {
			return out, apperrors.New(apperrors.Conflict, "同一请求 ID 不能用于不同问题")
		}
		return dto.SideRequestSubmission{Request: existing, Reused: true}, nil
	}
	if snap == nil {
		return out, apperrors.New(apperrors.Conflict, "尚无上下文快照，请先运行主 Agent")
	}
	if err := reservation.Prepare(*snap); err != nil {
		return out, err
	}
	agentQuestion, err := expand(in.Question)
	if err != nil {
		return out, err
	}
	e, err := reservation.Begin(ctx, in, agentQuestion)
	if err != nil {
		return out, err
	}
	return dto.SideRequestSubmission{Request: e}, nil
}

func (s *service) Cancel(ctx context.Context, id string) error {
	if s.store == nil || s.runs == nil {
		return apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	e, err := s.store.Request(ctx, id)
	if err != nil {
		return err
	}
	if e == nil {
		return apperrors.New(apperrors.NotFound, "side question not found")
	}
	s.runs.Cancel(e.ID)
	return nil
}
