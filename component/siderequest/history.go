package siderequest

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) History(ctx context.Context, prepared dto.SideRequestContext, before int64) (dto.SideRequestHistory, error) {
	out := dto.SideRequestHistory{}
	if s.store == nil {
		return out, apperrors.New(apperrors.Unavailable, "旁路服务不可用")
	}
	key := prepared.Parent.Key()
	items, err := s.store.History(ctx, key, before, 21)
	if err != nil {
		return out, err
	}
	if len(items) > 20 {
		items = items[:20]
		out.NextCursor = items[len(items)-1].Ordinal
	}
	current, err := s.store.Current(ctx, key)
	if err != nil {
		return out, err
	}
	out.Items, out.Current = items, current
	if snap := prepared.Snapshot; snap != nil {
		_, modelErr := s.executor.Provider(snap.Model)
		reason := ""
		if modelErr != nil {
			reason = modelErr.Error()
		}
		out.Snapshot = &dto.SideRequestSnapshotInfo{CapturedAt: snap.CapturedAt, Model: snap.Model, Available: modelErr == nil, Reason: reason}
	}
	return out, nil
}
