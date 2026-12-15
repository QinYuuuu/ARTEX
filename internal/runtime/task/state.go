package task

import (
	"sync"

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

// LifecycleSnapshot shares the creation and recovery representation. The handle
// owns its copy and detaches pointer and slice fields on every read and update.
type LifecycleSnapshot = dto.TaskLifecycle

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
	return controlState(s.lifecycle)
}

func controlState(l LifecycleSnapshot) LifecycleState {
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

// updateLifecycle atomically updates a detached copy and copies it back before
// publication. The callback must not re-enter taskState or the registry, or do I/O.
func (s *taskState) updateLifecycle(update func(*LifecycleSnapshot)) {
	if update == nil {
		return
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	state := cloneLifecycle(s.lifecycle)
	update(&state)
	s.lifecycle = cloneLifecycle(state)
}

// RemoveSource publishes inherited-scope removal under the lifecycle lock.
func (s *taskState) RemoveSource(id int64) {
	s.updateLifecycle(func(state *LifecycleSnapshot) {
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
	s.updateLifecycle(func(state *LifecycleSnapshot) {
		state.Name = metadata.Name
		state.PinnedAt = metadata.PinnedAt
	})
}

func (s *taskState) UpdateCompanyIDs(update func([]int64) []int64) {
	s.updateLifecycle(func(state *LifecycleSnapshot) {
		state.CompanyIDs = update(state.CompanyIDs)
	})
}

func (s *taskState) UpdateCategory(update func(*int64, string) (*int64, string)) {
	s.updateLifecycle(func(state *LifecycleSnapshot) {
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
