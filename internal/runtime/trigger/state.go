// Package trigger owns per-agent queues, concurrency limits and lifecycle
// admission. The consumer selects and executes events outside the queue lock.
package trigger

import (
	"context"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/lifecycle"
)

// Queue reserves one execution slot for each nonempty batch it returns.
// The consumer must Complete the run before releasing its lifecycle reservation.
type Queue interface {
	Submit(dto.TriggerFire, dto.TriggerBehavior) (batch dto.TriggerBatch, finish func())
	// Restore returns the unselected events of a multi-event batch, even
	// when none remain. It can reserve another slot if capacity permits.
	Restore(agentKey string, remaining []dto.TriggerFire) (batch dto.TriggerBatch, finish func())
	Complete(agentKey string) (batch dto.TriggerBatch, finish func())
	Idle() bool
}

type state struct {
	ctx       context.Context
	admission lifecycle.Group
	mu        sync.Mutex
	agents    map[string]*agentQueue
}

type agentQueue struct {
	pending   []dto.TriggerFire
	behavior  dto.TriggerBehavior
	active    int
	selecting bool // an earlier batch may still return events ahead of pending
}

// New creates the single queue owner from the application context and admission.
func New(ctx context.Context, admission lifecycle.Group) (Queue, error) {
	if ctx == nil {
		return nil, errNilContext
	}
	if admission == nil {
		return nil, errNilAdmission
	}
	return &state{ctx: ctx, admission: admission, agents: make(map[string]*agentQueue)}, nil
}

func (s *state) Submit(run dto.TriggerFire, behavior dto.TriggerBehavior) (dto.TriggerBatch, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.agents[run.AgentKey]
	if q == nil {
		q = &agentQueue{}
		s.agents[run.AgentKey] = q
	}
	q.behavior = behavior
	q.pending = append(q.pending, run)
	return s.reserveLocked(q)
}

func (s *state) Restore(agentKey string, remaining []dto.TriggerFire) (dto.TriggerBatch, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.agents[agentKey]
	if len(remaining) > 0 {
		q.pending = append(remaining, q.pending...)
	}
	q.selecting = false
	return s.reserveLocked(q)
}

func (s *state) Complete(agentKey string) (dto.TriggerBatch, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.agents[agentKey]
	q.active--
	if q.active == 0 && len(q.pending) == 0 {
		delete(s.agents, agentKey)
		return dto.TriggerBatch{}, nil
	}
	return s.reserveLocked(q)
}

// reserveLocked transfers ownership of the pending slice. New submissions use
// a separate slice until the consumer has returned any unselected events.
func (s *state) reserveLocked(q *agentQueue) (dto.TriggerBatch, func()) {
	if q.selecting || len(q.pending) == 0 || s.ctx.Err() != nil {
		return dto.TriggerBatch{}, nil
	}
	limit := 1
	if q.behavior.RunMode == "parallel" {
		limit = q.behavior.MaxParallel
	}
	if limit > 0 && q.active >= limit {
		return dto.TriggerBatch{}, nil
	}
	_, finish, ok := s.admission.Begin(s.ctx)
	if !ok {
		return dto.TriggerBatch{}, nil
	}
	batch := dto.TriggerBatch{Events: q.pending, Behavior: q.behavior}
	q.pending = nil
	q.active++
	q.selecting = len(batch.Events) > 1
	return batch, finish
}

func (s *state) Idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.agents) == 0
}
