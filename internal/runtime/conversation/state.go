// Package conversation owns standalone conversation admission and cancellation.
package conversation

import (
	"context"
	"sync"
)

type turn struct {
	busy   bool
	cancel context.CancelCauseFunc
}

// State has one owner per application; its zero value is ready for use.
// The HTTP component and background runners borrow this same state.
type State struct {
	mu    sync.Mutex
	turns map[int64]turn
}

func (s *State) put(id int64, t turn) {
	if s.turns == nil {
		s.turns = make(map[int64]turn)
	}
	s.turns[id] = t
}

func (s *State) acquire(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turns[id]
	if t.busy {
		return false
	}
	t.busy = true
	s.put(id, t)
	return true
}

// markBusy preserves the background runners' unconditional busy publication.
func (s *State) markBusy(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turns[id]
	t.busy = true
	s.put(id, t)
}

func (s *State) Running(ids []int64) map[int64]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		out[id] = s.turns[id].busy
	}
	return out
}

func (s *State) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.turns {
		if t.busy {
			return false
		}
	}
	return true
}

// setCancel publishes cancellation before the caller starts the background run.
func (s *State) setCancel(id int64, cancel context.CancelCauseFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.turns[id]
	t.cancel = cancel
	s.put(id, t)
}

// Cancel leaves admission closed until the runner finishes its cleanup.
func (s *State) Cancel(id int64, cause error) bool {
	s.mu.Lock()
	cancel := s.turns[id].cancel
	s.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel(cause)
	return true
}

func (s *State) finishTurn(id int64, cancel context.CancelCauseFunc, cause error) {
	cancel(cause)
	s.mu.Lock()
	delete(s.turns, id)
	s.mu.Unlock()
}
