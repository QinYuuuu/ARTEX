package task

import "github.com/Autumn-27/artex/common/dto"

// TaskSnapshot is a detached runtime read model, not an HTTP response. Lifecycle
// timestamps retain their original units (QueuedAt is nanoseconds, others seconds).
// Status is the resolved runtime status; the component assembles the business DTO.
type TaskSnapshot struct {
	Info      dto.TaskInfo
	Lifecycle LifecycleSnapshot
	LLM       LLMState
	Status    string
}

// Snapshot copies each state domain under its own lock, preserving the existing
// lock order. It does not claim atomicity across lifecycle and model publications.
func (s *taskState) Snapshot(info dto.TaskInfo) TaskSnapshot {
	return TaskSnapshot{Info: info, Lifecycle: s.SnapshotLifecycle(), LLM: s.TaskLLMState()}
}
