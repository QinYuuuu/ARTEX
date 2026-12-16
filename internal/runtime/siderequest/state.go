// Package siderequest owns active side requests, snapshot caches and their locks.
package siderequest

import (
	"context"
	"strconv"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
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
	commands     chan struct{}
	store        db.SideRequestStore
	models       Models
	outputTokens int
	mu           sync.Mutex
	runs         map[string]run
	ctx          context.Context
	users        lifecycle.Group
	snapshots    snapshotState
}

func New(ctx context.Context, users lifecycle.Group, models Models, outputTokens int) *State {
	return &State{
		ctx: ctx, users: users, runs: make(map[string]run), commands: make(chan struct{}, 1),
		store: db.NewSideRequestStore(), models: models, outputTokens: outputTokens,
	}
}

// Serialize submissions, clears and checkpoint writes. DrainTask must also
// be able to stop waiting for a command when its caller's budget expires.
func (s *State) lock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.commands <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *State) unlock() { <-s.commands }

func (s *State) occupancy(key string) (count int, busy bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.parent.Key() == key {
			busy = true
		}
	}
	return len(s.runs), busy
}

func (s *State) Cancel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.runs[id]; ok {
		r.cancel()
	}
}

func (s *State) cancelWhere(match func(dto.SideQuestionParent) bool) []<-chan struct{} {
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
	s.lock(context.Background())
	defer s.unlock()
	s.cancelWhere(func(p dto.SideQuestionParent) bool { return p == parent })
}

func (s *State) CancelConversation(id int64) {
	s.cancelWhere(func(p dto.SideQuestionParent) bool { return p.ConversationID == id })
}

func (s *State) Clear(ctx context.Context, p dto.SideQuestionParent) error {
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	key := p.Key()
	s.cancelWhere(func(parent dto.SideQuestionParent) bool { return parent.Key() == key })
	return s.store.Clear(ctx, key)
}
