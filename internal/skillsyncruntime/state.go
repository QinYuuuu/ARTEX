// Package skillsyncruntime owns skill synchronization state and its locks.
// Git operations, validation and snapshot persistence belong to the component.
package skillsyncruntime

import (
	"context"
	"sync"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
)

// State is shared by every reader and operation of one skill sync service.
// The zero value is ready for use; it starts no background work.
type State struct {
	mu         sync.Mutex
	pushMu     sync.Mutex
	status     dto.SkillSyncStatus
	lastConfig config.SkillGitSource
	stopped    bool
	syncCancel context.CancelFunc
	syncDone   chan struct{}
}

func (s *State) Snapshot() dto.SkillSyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.status
	if out.Current != nil {
		current := *out.Current
		out.Current = &current
	}
	if out.LastAttempt != nil {
		attempt := *out.LastAttempt
		out.LastAttempt = &attempt
	}
	if out.LastSuccess != nil {
		success := *out.LastSuccess
		out.LastSuccess = &success
	}
	return out
}

// Publish keeps the checkpoint commit and in-memory publication ordered. A nil
// commit restores an already validated checkpoint during service initialization.
func (s *State) Publish(snapshot dto.SkillSnapshot, commit func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if commit != nil {
		if err := commit(); err != nil {
			return err
		}
	}
	s.status.Current = &snapshot
	s.status.Managed = true
	return nil
}

func (s *State) Due(c config.SkillGitSource) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.status.Running && (c != s.lastConfig || s.status.LastAttempt == nil || time.Since(*s.status.LastAttempt) >= time.Duration(c.IntervalSeconds)*time.Second)
}

// Start admits one manual or scheduled sync, using the caller's application
// lifetime. The component supplies a single operation, not a polling loop.
func (s *State) Start(ctx context.Context, c config.SkillGitSource, run func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.status.Running {
		s.mu.Unlock()
		return apperrors.ErrSkillSyncBusy
	}
	if s.stopped {
		s.mu.Unlock()
		return context.Canceled
	}
	s.status.Running = true
	now := time.Now().UTC()
	s.status.LastAttempt = &now
	s.lastConfig = c
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	done := make(chan struct{})
	s.syncCancel, s.syncDone = cancel, done
	s.mu.Unlock()
	go func() {
		defer close(done)
		defer cancel()
		err := run(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.status.Running = false
		s.status.LastError = ""
		if err != nil {
			s.status.LastError = err.Error()
		} else {
			now := time.Now().UTC()
			s.status.LastSuccess = &now
		}
	}()
	return nil
}

// Stop rejects further syncs, cancels the admitted operation and joins it.
// The polling lifecycle calls this before releasing shared resources.
func (s *State) Stop() {
	s.mu.Lock()
	s.stopped = true
	cancel, done := s.syncCancel, s.syncDone
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// BeginPush preserves the independent exclusion of explicit Git pushes.
// Pushes continue to follow their request context, separately from syncs.
func (s *State) BeginPush() (func(), error) {
	if !s.pushMu.TryLock() {
		return nil, apperrors.ErrSkillSyncBusy
	}
	return s.pushMu.Unlock, nil
}
