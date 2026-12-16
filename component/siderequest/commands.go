package siderequest

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/requestid"
)

func (s *service) Clear(ctx context.Context, p dto.SideQuestionParent) error {
	if s.store == nil || s.runs == nil {
		return apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	key := p.Key()
	unlock := s.runs.LockCommands()
	defer unlock()
	s.runs.CancelWhere(func(parent dto.SideQuestionParent) bool { return parent.Key() == key })
	return s.store.Clear(ctx, key)
}

func (s *service) Submit(ctx context.Context, prepared dto.SideRequestContext, in dto.SideRequestInput) (dto.SideRequestSubmission, error) {
	out := dto.SideRequestSubmission{}
	if s.store == nil || s.runs == nil {
		return out, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	runParent, finish, admitted := s.runs.Begin()
	if !admitted {
		return out, apperrors.New(apperrors.Unavailable, "server is stopping")
	}
	detached := false
	defer func() {
		if !detached {
			finish()
		}
	}()
	p, snap := prepared.Parent, prepared.Snapshot
	key := p.Key()
	in.Question = strings.TrimSpace(in.Question)
	if in.Question == "" || len([]rune(in.Question)) > 4000 || !requestid.Valid(in.ClientID) {
		return out, apperrors.New(apperrors.Invalid, "问题须为 1–4000 字符，并提供有效请求 ID")
	}
	unlock := s.runs.LockCommands()
	defer unlock()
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
	provider, err := s.executor.Provider(snap.Model)
	if err != nil {
		return out, apperrors.New(apperrors.Conflict, err.Error())
	}
	count, busy := s.runs.Occupancy(key)
	if busy {
		return out, apperrors.New(apperrors.Conflict, db.ErrSideBusy.Error())
	}
	if count >= 4 {
		return out, apperrors.New(apperrors.RateLimited, "旁路请求已达并发上限，请稍后重试")
	}
	agentQuestion, err := s.mentions.Compose(ctx, in.Question)
	if err != nil {
		return out, err
	}
	if err = s.store.SaveSnapshot(ctx, *snap); err != nil {
		return out, err
	}
	e, created, err := s.store.Start(ctx, *snap, in.ClientID, in.Question)
	if err != nil {
		return out, apperrors.New(apperrors.Conflict, err.Error())
	}
	if created {
		detached = true
		s.runs.Start(runParent, 120*time.Second, e.ID, p, finish, func(runCtx context.Context, cancel context.CancelFunc) {
			s.executor.Run(runCtx, cancel, *e, p, provider, *snap, agentQuestion)
		})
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
