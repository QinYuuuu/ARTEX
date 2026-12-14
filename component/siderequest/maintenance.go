package siderequest

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
)

type maintenance struct {
	store db.SideRequestStore
	runs  *sideruntime.State
}

// NewMaintenance borrows initialized resources. Recovery and periodic flushing
// are explicitly invoked by the application lifecycle, never by constructors.
func NewMaintenance(cfg *config.Config) (component.SideRequestMaintenance, error) {
	runs, err := sideruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &maintenance{store: db.NewSideRequestStore(), runs: runs}, nil
}

func (s *maintenance) Recover(ctx context.Context) error {
	if s.store == nil {
		return nil
	}
	return s.store.Interrupt(ctx)
}

func (s *maintenance) Flush() {
	if s.runs == nil || s.store == nil {
		return
	}
	unlock := s.runs.LockCommands()
	defer unlock()
	pending := s.runs.TakePendingSnapshots()
	for _, snap := range pending {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err := s.store.SaveSnapshot(ctx, snap)
		cancel()
		s.runs.CompleteSnapshot(snap, err != nil && !errors.Is(err, db.ErrSideParentGone))
		if err != nil && !errors.Is(err, db.ErrSideParentGone) {
			log.Printf("[btw] checkpoint persistence: %v", err)
		}
	}
}

// Called after the task admission barrier closes and the main loops drain.
// Wait for final answer/usage writes before taking the archive snapshot.
func (s *maintenance) DrainTask(ctx context.Context, taskID string) error {
	if s.runs == nil {
		return nil
	}
	id, _ := strconv.ParseInt(taskID, 10, 64)
	unlock := s.runs.LockCommands()
	done := s.runs.CancelWhere(func(p dto.SideQuestionParent) bool { return p.TaskID == id })
	unlock()
	for _, ch := range done {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.Flush()
	// A failed flush must not silently leave the latest checkpoint out of archive.
	if s.runs.HasPendingSnapshots(id) {
		return errors.New("旁路上下文尚未保存，请重试")
	}
	return nil
}
