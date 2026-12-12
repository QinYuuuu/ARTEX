package siderequest

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *service) Prepare(ctx context.Context, in dto.SideRequestParentRef, withSnapshot bool) (dto.SideRequestContext, error) {
	out := dto.SideRequestContext{}
	if s.store == nil || !s.Runtime.Ready() {
		return out, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	if in.ID <= 0 {
		return out, apperrors.New(apperrors.Invalid, "bad id")
	}
	if in.Kind == "conversation" {
		c, err := s.conversations.GetConversation(in.ID)
		if err != nil {
			return out, err
		}
		if c == nil {
			return out, apperrors.New(apperrors.NotFound, "conversation not found")
		}
		out.Parent.ConversationID = in.ID
	} else {
		expID, ok := s.registry.ExplorationID(in.TaskKey)
		if !ok {
			return out, apperrors.New(apperrors.NotFound, "task not found")
		}
		pt, err := s.tasks.GetTask(in.ID)
		if err != nil {
			return out, err
		}
		if pt == nil || s.queries.IsDeleting(in.TaskKey) {
			return out, apperrors.New(apperrors.Conflict, "任务已归档或正在删除")
		}
		out.Parent.TaskID, out.Parent.ExplorationID = in.ID, expID
		if in.Kind == "worker" {
			if in.IntentID <= 0 {
				return out, apperrors.New(apperrors.Invalid, "bad intent id")
			}
			n, err := s.explorations(expID).GetNode(in.IntentID)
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
		snap := s.Runtime.LatestSnapshot(out.Parent)
		if snap == nil {
			var err error
			snap, err = s.store.Snapshot(ctx, out.Parent.Key())
			if err != nil {
				return out, err
			}
		}
		out.Snapshot = snap
	}
	return out, nil
}
