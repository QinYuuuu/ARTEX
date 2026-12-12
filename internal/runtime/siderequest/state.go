// Package siderequest owns active side requests, snapshot caches and their locks.
package siderequest

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/lifecycle"
)

type run struct {
	parent dto.SideQuestionParent
	cancel context.CancelFunc
	done   chan struct{}
}

// State is shared by submissions, clears, snapshot flushes and task drains.
// Construct it once with the application's existing resource-user group.
type State struct {
	commands  sync.Mutex
	mu        sync.Mutex
	runs      map[string]run
	ctx       context.Context
	users     *lifecycle.Group
	snapshots snapshotState
}

func New(ctx context.Context, users *lifecycle.Group) *State {
	return &State{ctx: ctx, users: users, runs: make(map[string]run)}
}

func (s *State) Begin() (context.Context, func(), bool) { return s.users.Begin(s.ctx) }

// LockCommands serializes short admission and storage operations, never inference.
func (s *State) LockCommands() func() {
	s.commands.Lock()
	return s.commands.Unlock
}

func (s *State) Occupancy(key string) (count int, busy bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.parent.Key() == key {
			busy = true
		}
	}
	return len(s.runs), busy
}

// Start publishes the run before launching it. The caller holds LockCommands
// and transfers its Begin reservation to this worker. Completion is published
// only after execute has finished all persistence and child-goroutine cleanup.
func (s *State) Start(parent context.Context, timeout time.Duration, id string, p dto.SideQuestionParent, finish func(), execute func(context.Context, context.CancelFunc)) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	r := run{parent: p, cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	s.runs[id] = r
	s.mu.Unlock()
	go func() {
		defer finish()
		defer func() {
			cancel()
			s.mu.Lock()
			close(r.done)
			delete(s.runs, id)
			s.mu.Unlock()
		}()
		execute(ctx, cancel)
	}()
}

func (s *State) Cancel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.runs[id]; ok {
		r.cancel()
	}
}

func (s *State) CancelWhere(match func(dto.SideQuestionParent) bool) []<-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	var done []<-chan struct{}
	for _, r := range s.runs {
		if match(r.parent) {
			r.cancel()
			done = append(done, r.done)
		}
	}
	return done
}

func (s *State) CancelWorker(taskID string, explorationID, intentID int64) {
	if s == nil {
		return
	}
	id, _ := strconv.ParseInt(taskID, 10, 64)
	parent := dto.SideQuestionParent{TaskID: id, ExplorationID: explorationID, IntentID: intentID}
	unlock := s.LockCommands()
	defer unlock()
	s.CancelWhere(func(p dto.SideQuestionParent) bool { return p == parent })
}
