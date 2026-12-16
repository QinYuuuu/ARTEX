package siderequest

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

func (s *State) Recover(ctx context.Context) error {
	if s.store == nil {
		return nil
	}
	return s.store.Interrupt(ctx)
}

// Cron and the final shutdown flush both run independently of cancellation.
func (s *State) Flush() {
	s.lock(context.Background())
	defer s.unlock()
	s.flushLocked(context.Background())
}

func (s *State) flushLocked(ctx context.Context) {
	if s.store == nil {
		return
	}
	for _, snap := range s.takePendingSnapshots() {
		if ctx.Err() != nil {
			s.completeSnapshot(snap, true)
			continue
		}
		writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := s.store.SaveSnapshot(writeCtx, snap)
		cancel()
		retry := err != nil && !errors.Is(err, db.ErrSideParentGone)
		s.completeSnapshot(snap, retry)
		if retry {
			log.Printf("[btw] checkpoint persistence: %v", err)
		}
	}
}

// The caller has closed task admission. Leave the command lock free during
// final answer writes, then check for unsaved snapshots under the same lock
// as cron so a batch being flushed cannot appear to be empty.
func (s *State) DrainTask(ctx context.Context, taskID string) error {
	id, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || id <= 0 {
		return errors.New("任务 id 无效")
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	done := s.cancelWhere(func(p dto.SideQuestionParent) bool { return p.TaskID == id })
	s.unlock()
	for _, ch := range done {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	s.flushLocked(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.hasPendingSnapshots(id) {
		return errors.New("旁路上下文尚未保存，请重试")
	}
	return nil
}
