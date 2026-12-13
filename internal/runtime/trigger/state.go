// Package trigger owns the in-memory per-agent trigger queues, run counts,
// behavior snapshots and the lock that protects them. Business decisions
// (conditions, merge rules, message assembly) are supplied by a Policy; the
// runtime only schedules admitted runs.
package trigger

import (
	"context"
	"log"
	"math"
	"sync"
)

// Run is one queued fire. Business fields stay on the value so the owning
// component can merge and render messages without runtime knowledge.
type Run struct {
	AgentKey  string
	Title     string
	Message   string
	TaskID    int64
	TaskDesc  string
	TaskGoal  string
	Mergeable bool
}

// Behavior is an agent's trigger post-processing configuration snapshot.
type Behavior struct {
	RunMode     string // serial | parallel
	MergeMode   string // by_task | all | none (serial only)
	MaxParallel int    // parallel per-agent limit; <=0 = unlimited
}

// Policy is the business decision surface. Coalesce runs under the queue lock:
// it must be pure and must not call back into the queue or block. Execute runs
// outside the lock and may create a conversation, persist records and run a turn.
type Policy interface {
	Coalesce(queue []Run, behavior Behavior) (prepared Run, rest []Run)
	Execute(Run)
}

// Admission reserves an application-lifecycle slot before a run starts. The
// owner's shared lifecycle group provides it, so exit waiting covers admitted
// trigger runs together with the rest of the application's users.
type Admission interface {
	Begin(context.Context) (context.Context, func(), bool)
}

// State has one owner per application. Its zero value is not ready; construct it
// with New.
type State struct {
	ctx       context.Context
	admission Admission

	mu       sync.Mutex
	queues   map[string][]Run
	active   map[string]int
	behavior map[string]Behavior
	policies map[string]Policy
}

// New creates the single queue owner from the application context and admission.
func New(ctx context.Context, admission Admission) (*State, error) {
	if ctx == nil {
		return nil, errNilContext
	}
	if admission == nil {
		return nil, errNilAdmission
	}
	return &State{
		ctx:       ctx,
		admission: admission,
		queues:    map[string][]Run{},
		active:    map[string]int{},
		behavior:  map[string]Behavior{},
		policies:  map[string]Policy{},
	}, nil
}

// Submit snapshots the agent's behavior, appends the fire and pumps the queue.
// The behavior read happens in the caller, before this lock is taken.
func (s *State) Submit(agentKey string, behavior Behavior, run Run, policy Policy) {
	s.mu.Lock()
	s.behavior[agentKey] = behavior
	s.policies[agentKey] = policy
	s.queues[agentKey] = append(s.queues[agentKey], run)
	s.pumpLocked(agentKey)
	s.mu.Unlock()
}

// Idle reports whether no run is active or queued for any agent.
func (s *State) Idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, queue := range s.queues {
		if len(queue) > 0 {
			return false
		}
	}
	for _, active := range s.active {
		if active > 0 {
			return false
		}
	}
	return true
}

// pumpLocked launches queued fires up to the agent's concurrency limit. Serial
// uses one slot; parallel uses maxParallel (<=0 = unlimited). Caller holds mu.
func (s *State) pumpLocked(agentKey string) {
	if s.ctx.Err() != nil {
		return
	}
	policy := s.policies[agentKey]
	if policy == nil {
		return
	}
	behavior := s.behavior[agentKey]
	limit := 1
	if behavior.RunMode == "parallel" {
		if behavior.MaxParallel <= 0 {
			limit = math.MaxInt
		} else {
			limit = behavior.MaxParallel
		}
	}
	for s.active[agentKey] < limit && len(s.queues[agentKey]) > 0 {
		_, finish, ok := s.admission.Begin(s.ctx)
		if !ok {
			return
		}
		item, rest := policy.Coalesce(s.queues[agentKey], behavior)
		s.queues[agentKey] = rest
		s.active[agentKey]++
		go func() {
			defer finish()
			s.runAndPump(agentKey, item, policy)
		}()
	}
}

// runAndPump executes one fire to completion, then fills the freed slot. A panic
// is recovered so a failed run cannot wedge the agent's queue.
func (s *State) runAndPump(agentKey string, item Run, policy Policy) {
	s.execute(agentKey, item, policy)

	s.mu.Lock()
	s.active[agentKey]--
	if s.active[agentKey] <= 0 && len(s.queues[agentKey]) == 0 {
		delete(s.active, agentKey)
		delete(s.queues, agentKey)
		delete(s.behavior, agentKey)
		delete(s.policies, agentKey)
	} else {
		s.pumpLocked(agentKey)
	}
	s.mu.Unlock()
}

// execute keeps recovery scoped to the business run so the slot is always
// released and the queue keeps draining after a panic.
func (s *State) execute(agentKey string, item Run, policy Policy) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[trigger] run for %s panicked: %v", agentKey, r)
		}
	}()
	policy.Execute(item)
}
