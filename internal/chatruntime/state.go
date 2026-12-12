// Package chatruntime owns task-chat state and attachment operation lifetimes.
package chatruntime

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

type turn struct {
	busy   bool
	cancel context.CancelCauseFunc
}

// State has one owner per application. Its zero value is ready for use.
type State struct {
	mu      sync.Mutex
	turns   map[string]turn
	uploads map[string]func()
}

// Locked is valid only during WithLock. It keeps admission and cancellation
// under the same lock without exposing the maps or their mutex.
type Locked struct{ state *State }

func (s *State) WithLock(fn func(*Locked) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turns == nil {
		s.turns = make(map[string]turn)
	}
	return fn(&Locked{state: s})
}

func (v *Locked) Busy(id string) bool { return v.state.turns[id].busy }
func (v *Locked) Start(id string, cancel context.CancelCauseFunc) {
	v.state.turns[id] = turn{busy: true, cancel: cancel}
}

func (s *State) Busy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turns[id].busy
}

// Cancel leaves the busy marker until the running turn finishes.
func (s *State) Cancel(id string, cause error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cancel := s.turns[id].cancel
	if cancel == nil {
		return false
	}
	cancel(cause)
	return true
}

func (s *State) Finish(id string, cancel context.CancelCauseFunc, cause error) {
	cancel(cause)
	s.mu.Lock()
	delete(s.turns, id)
	s.mu.Unlock()
}

// HoldUpload retains the runtime release handle behind an opaque value token.
func (s *State) HoldUpload(release func()) string {
	id := uuid.NewString()
	s.mu.Lock()
	if s.uploads == nil {
		s.uploads = make(map[string]func())
	}
	s.uploads[id] = release
	s.mu.Unlock()
	return id
}

// FinishUpload is idempotent and releases outside the chat-state lock.
func (s *State) FinishUpload(id string) {
	s.mu.Lock()
	release := s.uploads[id]
	delete(s.uploads, id)
	s.mu.Unlock()
	if release != nil {
		release()
	}
}
