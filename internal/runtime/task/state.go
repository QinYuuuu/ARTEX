package task

import (
	"sync"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

// taskState owns one task's mutable lifecycle, model chain and notifications together
// with their locks. Its zero value is ready to use; it must not be copied after first use.
// Registry state-change / company locks and membership locks, when needed,
// precede these locks. No method acquires a registry lock or performs I/O.
// Lifecycle, model and trigger locks are never held together.
type taskState struct {
	lifecycleMu sync.RWMutex
	lifecycle   LifecycleSnapshot
	llmMu       sync.RWMutex
	llm         LLMState

	notifyOnce sync.Once
	notify     chan struct{}
	// Triggers accumulate independently of coalesced wakeups until a round
	// explicitly drains them after its lifecycle gates.
	trigMu          sync.Mutex
	pendingTriggers []dto.TaskTriggerEvent
}

// LifecycleSnapshot is a detached view of the lifecycle and the metadata and
// inherited scope protected by the same lock. QueuedAt is Unix nanoseconds to
// preserve FIFO order within a second; all other timestamps are Unix seconds.
// A zero timestamp means unset.
type LifecycleSnapshot struct {
	Name          string
	PinnedAt      int64
	Status        string
	Paused        bool
	Queued        bool
	QueuedAt      int64
	QueueMode     string
	CompletedAt   int64
	FirstRunAt    int64
	DeadlineAt    int64
	SourceTaskIDs []int64
	CompanyIDs    []int64
	CategoryID    *int64
	CategoryName  string
}

func cloneLifecycle(state LifecycleSnapshot) LifecycleSnapshot {
	state.SourceTaskIDs = append([]int64(nil), state.SourceTaskIDs...)
	state.CompanyIDs = append([]int64(nil), state.CompanyIDs...)
	state.CategoryID = cloneInt64Ptr(state.CategoryID)
	return state
}

// LifecycleState reads only the control flags without copying inherited scope.
func (s *taskState) LifecycleState() LifecycleState {
	s.lifecycleMu.RLock()
	defer s.lifecycleMu.RUnlock()
	return s.lifecycle.controlState()
}

func (l LifecycleSnapshot) controlState() LifecycleState {
	return LifecycleState{
		Status: l.Status, Paused: l.Paused, Queued: l.Queued,
		Terminal: dto.IsTaskTerminal(l.Status),
	}
}

func (s *taskState) SnapshotLifecycle() LifecycleSnapshot {
	s.lifecycleMu.RLock()
	defer s.lifecycleMu.RUnlock()
	return cloneLifecycle(s.lifecycle)
}

// UpdateLifecycle atomically updates a detached copy and copies it back before
// publication. The callback must not re-enter taskState or the registry, or do I/O.
func (s *taskState) UpdateLifecycle(update func(*LifecycleSnapshot)) {
	if update == nil {
		return
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	state := cloneLifecycle(s.lifecycle)
	update(&state)
	s.lifecycle = cloneLifecycle(state)
}

// Lifecycle returns the scheduler's lifecycle view with explicit time units.
func (s *taskState) Lifecycle() Lifecycle {
	state := s.SnapshotLifecycle()
	return Lifecycle{
		Status:      state.Status,
		Paused:      state.Paused,
		Queued:      state.Queued,
		QueuedAt:    timeFromUnixNano(state.QueuedAt),
		QueueMode:   state.QueueMode,
		CompletedAt: timeFromUnix(state.CompletedAt),
		FirstRunAt:  timeFromUnix(state.FirstRunAt),
		DeadlineAt:  timeFromUnix(state.DeadlineAt),
	}
}

// ApplyLifecycle publishes a committed transition without replacing metadata
// or inherited scope. Persistence and publication ordering belongs to Registry.
func (s *taskState) ApplyLifecycle(state Lifecycle) {
	s.UpdateLifecycle(func(current *LifecycleSnapshot) {
		current.Status = state.Status
		current.Paused = state.Paused
		current.Queued = state.Queued
		current.QueuedAt = unixNanoOrZeroTime(state.QueuedAt)
		current.QueueMode = state.QueueMode
		current.CompletedAt = unixOrZeroTime(state.CompletedAt)
		current.FirstRunAt = unixOrZeroTime(state.FirstRunAt)
		current.DeadlineAt = unixOrZeroTime(state.DeadlineAt)
	})
}

// RemoveSource publishes inherited-scope removal under the lifecycle lock.
func (s *taskState) RemoveSource(id int64) {
	s.UpdateLifecycle(func(state *LifecycleSnapshot) {
		kept := state.SourceTaskIDs[:0]
		for _, source := range state.SourceTaskIDs {
			if source != id {
				kept = append(kept, source)
			}
		}
		state.SourceTaskIDs = kept
	})
}

func (s *taskState) SetMetadata(metadata dto.TaskMetadata) {
	s.UpdateLifecycle(func(state *LifecycleSnapshot) {
		state.Name = metadata.Name
		state.PinnedAt = metadata.PinnedAt
	})
}

func (s *taskState) UpdateCompanyIDs(update func([]int64) []int64) {
	s.UpdateLifecycle(func(state *LifecycleSnapshot) {
		state.CompanyIDs = update(state.CompanyIDs)
	})
}

func (s *taskState) UpdateCategory(update func(*int64, string) (*int64, string)) {
	s.UpdateLifecycle(func(state *LifecycleSnapshot) {
		state.CategoryID, state.CategoryName = update(state.CategoryID, state.CategoryName)
	})
}

func cloneLLM(state LLMState) LLMState {
	state.ProfileID = cloneInt64Ptr(state.ProfileID)
	state.ActiveID = cloneInt64Ptr(state.ActiveID)
	// Model chains have always serialized as [] rather than null.
	state.ProfileIDs = append(make([]int64, 0, len(state.ProfileIDs)), state.ProfileIDs...)
	return state
}

func (s *taskState) TaskLLMState() LLMState {
	s.llmMu.RLock()
	defer s.llmMu.RUnlock()
	return cloneLLM(s.llm)
}

// SetLLMState accepts equal revisions (failover within the same chain), but
// rejects a delayed publication from an older chain. Caller-owned values are
// copied so neither publication nor a snapshot exposes the live state.
func (s *taskState) SetLLMState(state LLMState) bool {
	s.llmMu.Lock()
	defer s.llmMu.Unlock()
	if state.ChainRevision < s.llm.ChainRevision {
		return false
	}
	s.llm = cloneLLM(state)
	return true
}

func cloneInt64Ptr(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func timeFromUnix(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

func timeFromUnixNano(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

func unixOrZeroTime(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func unixNanoOrZeroTime(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}
