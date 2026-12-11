package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *Server) controlTaskCore(id, action string) (dto.TaskControlResult, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.TaskControlResult{}, fmt.Errorf("task not found")
	}
	out, err := s.applyTaskControl(t, action)
	if err != nil {
		return dto.TaskControlResult{}, err
	}
	return dto.TaskControlResult{ID: out.ID, Paused: out.Paused, Queued: out.Queued, Status: out.Status}, nil
}

func (s *Server) controlIntentCore(ctx context.Context, id string, iid int64, action, reason, mode string) (dto.IntentControlResult, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.IntentControlResult{}, fmt.Errorf("task not found")
	}
	out, err := s.applyIntentControl(ctx, t, iid, action, reason, mode)
	if err != nil {
		return dto.IntentControlResult{}, err
	}
	result := dto.IntentControlResult{ID: out.ID, State: out.State}
	if out.Deleted != nil {
		result.Deleted = &dto.IntentCleanup{
			Intents: out.Deleted.Intents, Facts: out.Deleted.Facts,
			Findings: out.Deleted.Findings, Activities: out.Deleted.Activities,
		}
	}
	return result, nil
}

func (s *Server) rerunIntentCore(_ context.Context, id string, iid int64) (dto.IntentRerunResult, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.IntentRerunResult{}, fmt.Errorf("task not found")
	}
	before, err := t.Store.GetNode(iid)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	reopened, err := t.Store.ReopenIntent(iid)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	if !reopened {
		return dto.IntentRerunResult{}, apperrors.New(apperrors.Conflict, "该意图不是可重跑状态(仅 blocked/exhausted/stopped 可重跑)")
	}
	queued, err := s.admitTask(t, "resume")
	if err != nil {
		if rollbackErr := restoreRerunIntent(t, before); rollbackErr != nil {
			err = fmt.Errorf("%w; restore intent %d after admission failure: %v", err, iid, rollbackErr)
		}
		return dto.IntentRerunResult{}, err
	}
	log.Printf("[task] #%s 意图 #%d 已重开(重跑)", t.ID, iid)
	return dto.IntentRerunResult{ID: t.ID, Reopened: iid, Queued: queued}, nil
}

func (s *Server) rerunBlockedCore(_ context.Context, id string) (dto.IntentRerunResult, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.IntentRerunResult{}, fmt.Errorf("task not found")
	}
	intents, err := t.Store.ListByKind(db.KindIntent, 1000000)
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	before := make([]*db.Node, 0)
	for _, intent := range intents {
		if intent.State == "blocked" {
			copy := *intent
			before = append(before, &copy)
		}
	}
	n, err := t.Store.ReopenBlockedIntents()
	if err != nil {
		return dto.IntentRerunResult{}, err
	}
	queued := false
	if n > 0 {
		queued, err = s.admitTask(t, "resume")
		if err != nil {
			rollbackErrors := make([]string, 0)
			for _, intent := range before {
				if rollbackErr := restoreRerunIntent(t, intent); rollbackErr != nil {
					rollbackErrors = append(rollbackErrors, fmt.Sprintf("intent %d: %v", intent.ID, rollbackErr))
				}
			}
			if len(rollbackErrors) > 0 {
				err = fmt.Errorf("%w; restore blocked intents after admission failure: %s", err, strings.Join(rollbackErrors, "; "))
			}
			return dto.IntentRerunResult{}, err
		}
		log.Printf("[task] #%s 批量重开 %d 条 blocked 意图", t.ID, n)
	}
	return dto.IntentRerunResult{ID: t.ID, Reopened: n, Queued: queued}, nil
}

func (s *Server) sendWorkerMessageCore(ctx context.Context, id string, iid int64, message, requestID string) (dto.WorkerMessageResult, error) {
	t, ok := s.m.Task(id)
	if !ok {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	if s.engine.IsDeleting(t.ID) {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法向 Worker 发送消息")
	}
	lifecycle := t.lifecycleSnapshot()
	switch {
	case lifecycle.Paused || s.engine.IsPaused(t.ID):
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "任务已暂停，请先恢复任务再向 Worker 发送消息")
	case lifecycle.Queued:
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "排队中的任务无法向 Worker 发送消息")
	case isTerminalStatus(lifecycle.Status):
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "终态任务无法向 Worker 发送消息")
	case s.engine.isSettling(t.ID):
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "任务正在收尾，无法向 Worker 发送消息")
	}
	node, err := t.Store.GetNode(iid)
	if err != nil {
		return dto.WorkerMessageResult{}, err
	}
	if node == nil {
		if inherited, sourceErr := t.Store.GetNodeWithSources(iid); sourceErr == nil && inherited != nil && inherited.Inherited {
			return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "继承意图为只读，不能发送 Worker 消息")
		}
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.NotFound, "intent not found")
	}
	if node.Kind != db.KindIntent {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "node is not an intent")
	}
	if node.State != "paused" {
		return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, "仅已暂停的 Worker 可以发送消息，请先暂停")
	}
	agentMessage, err := s.composeChatMentionMessage(ctx, message)
	if err != nil {
		var app *apperrors.Error
		if errors.As(err, &app) && app.Kind == apperrors.Invalid {
			return dto.WorkerMessageResult{}, app
		}
		return dto.WorkerMessageResult{}, err
	}
	if err := s.engine.runDetachedIntent(s.ctx, t, iid, requestID, message, agentMessage); err != nil {
		if errors.Is(err, db.ErrIntentStateConflict) {
			return dto.WorkerMessageResult{}, apperrors.New(apperrors.Conflict, err.Error())
		}
		return dto.WorkerMessageResult{}, err
	}
	return dto.WorkerMessageResult{ID: iid, State: "running", Accepted: true, RequestID: requestID}, nil
}
