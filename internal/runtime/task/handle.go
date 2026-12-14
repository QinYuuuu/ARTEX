package task

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/hook"
)

// Guard keeps execution hooks and their audit trail on the same task. The
// implementation owns the log and returns detached entries and counts.
type Guard interface {
	Hooks() *hook.Registry
	Audit() []dto.TaskAuditEntry
	Attributions() map[string]int
}

// liveHandle owns one incarnation of a task. Only the immutable creation
// values participate in legacy JSON encoding. Stores are scoped by callers
// using Info().ExplorationID and never retained in the registry.
type liveHandle struct {
	dto.TaskInfo
	State `json:"-"`
	guard Guard
}

// NewHandle takes ownership of copies before the registry publishes the task.
// The pointer identity distinguishes a restored task from a stale handle.
func NewHandle(info dto.TaskInfo, lifecycle LifecycleSnapshot, llm LLMState, guard Guard) Handle {
	h := &liveHandle{TaskInfo: info, guard: guard}
	h.lifecycle = cloneLifecycle(lifecycle)
	h.SetLLMState(llm)
	return h
}

func (h *liveHandle) TaskID() string                 { return h.ID }
func (h *liveHandle) Info() dto.TaskInfo             { return h.TaskInfo }
func (h *liveHandle) Snapshot() TaskSnapshot         { return h.State.Snapshot(h.Info()) }
func (h *liveHandle) SetTaskLLMState(state LLMState) { h.SetLLMState(state) }

func (h *liveHandle) Hooks() *hook.Registry {
	if h.guard == nil {
		return nil
	}
	return h.guard.Hooks()
}

func (h *liveHandle) AuditSnapshot() (dto.TaskAudit, bool) {
	if h.guard == nil {
		return dto.TaskAudit{}, false
	}
	return dto.TaskAudit{Entries: h.guard.Audit(), Attributions: h.guard.Attributions()}, true
}
