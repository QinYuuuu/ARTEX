package exploration

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component/activity"
	"github.com/Autumn-27/artex/db"
)

func (s *service) Activity(ctx context.Context, in dto.ExplorationActivityQuery) (dto.ExplorationActivityPage, error) {
	out := dto.ExplorationActivityPage{Items: []dto.Activity{}}
	expID, ok := s.resolve(in.Task)
	if !ok {
		return out, nil
	}
	var rows []db.Activity
	var err error
	if in.Intent != nil {
		rows, out.Cursor, err = s.activity.ActivityListWithSources(expID, *in.Intent, in.Since, in.Limit)
	} else {
		rows, out.Cursor, err = s.activity.ActivityList(expID, nil, in.Since, in.Limit)
	}
	if err != nil {
		return out, err
	}
	out.Items = activity.FromRecords(rows)
	return out, nil
}

func (s *service) History(ctx context.Context, in dto.ExplorationHistoryQuery) (dto.ExplorationHistoryPage, error) {
	out := dto.ExplorationHistoryPage{}
	expID, ok := s.resolve(in.Task)
	if !ok {
		return out, apperrors.New(apperrors.NotFound, "task not found")
	}
	filter, ok := parseActivitySession(in.Session)
	if !ok {
		return out, apperrors.New(apperrors.Invalid, "bad session")
	}
	if filter.Main && filter.MainSeg == nil {
		seg, err := s.sessions.CurrentMainSeg(expID)
		if err != nil {
			return out, err
		}
		filter.MainSeg = &seg
	}
	sessionExpID, sourceTaskID, err := s.activitySessionIDs(expID, filter)
	if err != nil {
		return out, err
	}
	if sessionExpID == 0 || s.activity == nil {
		return out, apperrors.New(apperrors.NotFound, "session not found")
	}
	// The stream resumes from the current task even for inherited sessions.
	snapshot, err := s.activity.ActivityMaxID(expID)
	if err != nil {
		return out, err
	}
	var rows []db.Activity
	var more bool
	limit := min(in.Limit, 500)
	if sourceTaskID > 0 {
		rows, more, err = s.activity.ActivityPageForTerminalIntent(sessionExpID, *filter.NodeID, in.Before, limit)
	} else {
		rows, more, err = s.activity.ActivityPage(sessionExpID, filter, in.Before, limit)
	}
	if err != nil {
		return out, err
	}
	if sourceTaskID > 0 {
		for i := range rows {
			rows[i].SourceTaskID = sourceTaskID
			rows[i].Inherited = true
		}
	}
	earliest := in.Before
	if len(rows) > 0 {
		earliest = rows[0].ID
	}
	out.Items, out.SnapshotCursor, out.EarliestCursor, out.HasMore = activity.FromRecords(rows), snapshot, earliest, more
	return out, nil
}

func (s *service) Detail(ctx context.Context, task string, seq int64) (string, error) {
	expID, ok := s.resolve(task)
	if !ok {
		return "", apperrors.New(apperrors.NotFound, "no task")
	}
	return s.activity.ActivityDetailWithSources(expID, seq)
}

func (s *service) PrepareStream(ctx context.Context, id string) (dto.ExplorationTask, error) {
	task, ok := s.registry.ResolveExplorationTask(id)
	if !ok {
		return task, apperrors.New(apperrors.NotFound, "task not found")
	}
	return task, nil
}

func (s *service) Stream(ctx context.Context, task dto.ExplorationTask, in dto.ExplorationActivityQuery, emit func(*dto.Activity) error) error {
	// Subscribe before replay, and retain the exact resolved task for the stream.
	if s.activities == nil {
		return apperrors.New(apperrors.Unavailable, "activity stream is not initialized")
	}
	ch, unsub := s.activities.Subscribe(task.ID)
	defer unsub()
	since := in.Since
	const batch = 500
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, cursor, err := s.activity.ActivityList(task.ExplorationID, in.Intent, since, batch)
		if err != nil {
			return err
		}
		for _, row := range rows {
			a := activity.FromRecord(row)
			if err := emit(&a); err != nil {
				return err
			}
		}
		if cursor > since {
			since = cursor
		}
		if len(rows) < batch {
			break
		}
	}
	if err := emit(nil); err != nil {
		return err
	}
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case row, ok := <-ch:
			if !ok {
				return nil
			}
			if row.ID <= since {
				continue
			}
			if in.Intent != nil && (row.NodeID == nil || *row.NodeID != *in.Intent) {
				continue
			}
			since = row.ID
			a := activity.FromRecord(row)
			if err := emit(&a); err != nil {
				return err
			}
		case <-ping.C:
			if err := emit(nil); err != nil {
				return err
			}
		}
	}
}
