// Package trigger owns per-agent queueing, execution and cleanup.
package trigger

import (
	"context"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/artex/internal/runtime/conversation"
)

// Queue accepts events without exposing execution slots or cleanup callbacks.
type Queue interface {
	Submit(dto.TriggerFire, dto.TriggerBehavior)
}

// A batch owns one execution slot until runOne finishes.
type batch struct {
	events   []dto.TriggerFire
	behavior dto.TriggerBehavior
	finish   func()
}

type state struct {
	ctx       context.Context
	admission lifecycle.Group
	turns     conversation.Runtime
	mu        sync.Mutex
	agents    map[string]*agentQueue
}

type agentQueue struct {
	pending   []dto.TriggerFire
	behavior  dto.TriggerBehavior
	active    int
	selecting bool // an earlier batch may still return events ahead of pending
}

func (s *state) enqueue(run dto.TriggerFire, behavior dto.TriggerBehavior) batch {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return batch{}
	}
	q := s.agents[run.AgentKey]
	if q == nil {
		q = &agentQueue{}
		s.agents[run.AgentKey] = q
	}
	q.behavior = behavior
	q.pending = append(q.pending, run)
	return s.reserveLocked(q)
}

func (s *state) restore(agentKey string, remaining []dto.TriggerFire) batch {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.agents[agentKey]
	if len(remaining) > 0 {
		q.pending = append(remaining, q.pending...)
	}
	q.selecting = false
	return s.reserveLocked(q)
}

func (s *state) complete(agentKey string) batch {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.agents[agentKey]
	q.active--
	if q.active == 0 && len(q.pending) == 0 {
		delete(s.agents, agentKey)
		return batch{}
	}
	return s.reserveLocked(q)
}

// reserveLocked transfers ownership of the pending slice. New submissions use
// a separate slice until dispatch restores any unselected events.
func (s *state) reserveLocked(q *agentQueue) batch {
	if q.selecting || len(q.pending) == 0 || s.ctx.Err() != nil {
		return batch{}
	}
	limit := 1
	if q.behavior.RunMode == "parallel" {
		limit = q.behavior.MaxParallel
	}
	if limit > 0 && q.active >= limit {
		return batch{}
	}
	_, finish, ok := s.admission.Begin(s.ctx)
	if !ok {
		return batch{}
	}
	b := batch{events: q.pending, behavior: q.behavior, finish: finish}
	q.pending = nil
	q.active++
	q.selecting = len(b.events) > 1
	return b
}
