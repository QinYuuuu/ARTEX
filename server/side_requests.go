package server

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

// These use cases retain the existing runtime and stores during the HTTP-only
// migration. The compatibility adapter forwards them without duplicating rules.
func (s *Server) prepareSideRequest(ctx context.Context, in dto.SideRequestParentRef, withSnapshot bool) (dto.SideRequestContext, error) {
	out := dto.SideRequestContext{}
	if s.side == nil || s.m.pg == nil {
		return out, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	if in.ID <= 0 {
		return out, apperrors.New(apperrors.Invalid, "bad id")
	}
	if in.Kind == "conversation" {
		c, err := s.m.pg.GetConversation(in.ID)
		if err != nil {
			return out, err
		}
		if c == nil {
			return out, apperrors.New(apperrors.NotFound, "conversation not found")
		}
		out.Parent.ConversationID = in.ID
	} else {
		t, ok := s.m.Task(in.TaskKey)
		if !ok {
			return out, apperrors.New(apperrors.NotFound, "task not found")
		}
		pt, err := s.m.taskStore.GetTask(in.ID)
		if err != nil {
			return out, err
		}
		if pt == nil || s.engine.IsDeleting(t.ID) {
			return out, apperrors.New(apperrors.Conflict, "任务已归档或正在删除")
		}
		out.Parent.TaskID, out.Parent.ExplorationID = in.ID, t.ExpID
		if in.Kind == "worker" {
			if in.IntentID <= 0 {
				return out, apperrors.New(apperrors.Invalid, "bad intent id")
			}
			n, err := t.Store.GetNode(in.IntentID)
			if err != nil {
				return out, err
			}
			if n == nil || n.Kind != db.KindIntent {
				return out, apperrors.New(apperrors.NotFound, "intent not found")
			}
			if n.State == "stopped" {
				return out, apperrors.New(apperrors.Conflict, "Worker 已删除")
			}
			out.Parent.IntentID = in.IntentID
		}
	}
	if withSnapshot {
		snap, err := s.sideSnapshot(ctx, out.Parent)
		if err != nil {
			return out, err
		}
		out.Snapshot = snap
	}
	return out, nil
}

func (s *Server) clearSideRequests(ctx context.Context, p dto.SideQuestionParent) error {
	key := p.Key()
	s.side.commands.Lock()
	defer s.side.commands.Unlock()
	s.side.mu.Lock()
	for _, run := range s.side.runs {
		if run.key == key {
			run.cancel()
		}
	}
	s.side.mu.Unlock()
	return s.m.pg.ClearSideHistory(ctx, key)
}

func (s *Server) sideRequestHistory(ctx context.Context, prepared dto.SideRequestContext, before int64) (dto.SideRequestHistory, error) {
	out := dto.SideRequestHistory{}
	key := prepared.Parent.Key()
	items, err := s.m.pg.SideHistory(ctx, key, before, 21)
	if err != nil {
		return out, err
	}
	if len(items) > 20 {
		items = items[:20]
		out.NextCursor = items[len(items)-1].Ordinal
	}
	current, err := s.m.pg.CurrentSideRequest(ctx, key)
	if err != nil {
		return out, err
	}
	out.Items, out.Current = items, current
	if snap := prepared.Snapshot; snap != nil {
		_, modelErr := s.sideProvider(snap.Model)
		reason := ""
		if modelErr != nil {
			reason = modelErr.Error()
		}
		out.Snapshot = &dto.SideRequestSnapshotInfo{CapturedAt: snap.CapturedAt, Model: snap.Model, Available: modelErr == nil, Reason: reason}
	}
	return out, nil
}

func (s *Server) submitSideRequest(ctx context.Context, prepared dto.SideRequestContext, in dto.SideRequestInput) (dto.SideRequestSubmission, error) {
	out := dto.SideRequestSubmission{}
	runParent, finish, admitted := s.m.users.Begin(s.ctx)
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
	s.side.commands.Lock()
	defer s.side.commands.Unlock()
	if p.TaskID > 0 && s.engine.IsDeleting(strconv.FormatInt(p.TaskID, 10)) {
		return out, apperrors.New(apperrors.Conflict, "任务正在归档或删除")
	}
	if existing, err := s.m.pg.ExistingSideRequest(ctx, key, in.ClientID); err != nil {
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
	provider, err := s.sideProvider(snap.Model)
	if err != nil {
		return out, apperrors.New(apperrors.Conflict, err.Error())
	}
	s.side.mu.Lock()
	full := len(s.side.runs) >= 4
	busy := false
	for _, run := range s.side.runs {
		if run.key == key {
			busy = true
		}
	}
	s.side.mu.Unlock()
	if busy {
		return out, apperrors.New(apperrors.Conflict, db.ErrSideBusy.Error())
	}
	if full {
		return out, apperrors.New(apperrors.RateLimited, "旁路请求已达并发上限，请稍后重试")
	}
	agentQuestion, err := s.composeChatMentionMessage(ctx, in.Question)
	if err != nil {
		return out, err
	}
	if err = s.m.pg.SaveSideSnapshot(ctx, *snap); err != nil {
		return out, err
	}
	e, created, err := s.m.pg.StartSideRequest(ctx, *snap, in.ClientID, in.Question)
	if err != nil {
		return out, apperrors.New(apperrors.Conflict, err.Error())
	}
	if created {
		runCtx, cancel := context.WithTimeout(runParent, 120*time.Second)
		s.side.mu.Lock()
		s.side.runs[e.ID] = sideRun{key: key, parent: p, cancel: cancel, done: make(chan struct{})}
		s.side.mu.Unlock()
		detached = true
		go func() {
			defer finish()
			s.runSide(runCtx, cancel, *e, p, provider, *snap, agentQuestion)
		}()
	}
	return dto.SideRequestSubmission{Request: e}, nil
}

func (s *Server) sideRequest(ctx context.Context, id string) (*dto.SideRequest, error) {
	return s.m.pg.SideRequest(ctx, id)
}

func (s *Server) cancelSideRequest(ctx context.Context, id string) error {
	e, err := s.m.pg.SideRequest(ctx, id)
	if err != nil {
		return err
	}
	if e == nil {
		return apperrors.New(apperrors.NotFound, "side question not found")
	}
	s.side.mu.Lock()
	if run, ok := s.side.runs[e.ID]; ok {
		run.cancel()
	}
	s.side.mu.Unlock()
	return nil
}
