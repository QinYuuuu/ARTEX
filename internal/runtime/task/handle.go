package task

import (
	"strings"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/hook"
)

// LLMState is the live provider-chain state attached to one task handle.
type LLMState = dto.TaskLLMState

// LifecycleState is the live lifecycle snapshot task control needs. Terminal is
// derived from the same status snapshot as the pause and queue flags.
type LifecycleState struct {
	Status   string
	Paused   bool
	Queued   bool
	Terminal bool
}

// liveHandle owns one incarnation of a task. Only the immutable creation
// values participate in legacy JSON encoding. Stores are scoped by callers
// using Info().ExplorationID and never retained in the registry.
type liveHandle struct {
	dto.TaskInfo
	taskState `json:"-"`
	guard     Guard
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
func (h *liveHandle) Snapshot() TaskSnapshot         { return h.taskState.Snapshot(h.Info()) }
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

// notificationChannel initializes one buffered wakeup channel for the lifetime
// of this state, including notifications received before the consumer starts.
// It is never replaced or closed; consumers stop through their own context.
func (s *taskState) notificationChannel() chan struct{} {
	s.notifyOnce.Do(func() { s.notify = make(chan struct{}, 1) })
	return s.notify
}

// Wakeups exposes only the receive side. Receiving a coalesced wakeup does not
// consume trigger details: the caller drains them after its lifecycle gates.
func (s *taskState) Wakeups() <-chan struct{} {
	return s.notificationChannel()
}

// Notify signals that the asset/exploration graph changed (debounced consumer
// wakes the planner). Non-blocking.
func (s *taskState) Notify() {
	select {
	case s.notificationChannel() <- struct{}{}:
	default:
	}
}

// NotifyDone is Notify plus a hint: a worker just finished intentID and that is
// what triggered this wake-up. The planner reads the accumulated triggers next
// round so it can spell out which intent finished (+ its output). Events pile up
// (debounce) until the round drains them via DrainTriggers.
func (s *taskState) NotifyDone(intentID int64) {
	if intentID > 0 {
		s.trigMu.Lock()
		s.pendingTriggers = append(s.pendingTriggers, dto.TaskTriggerEvent{Kind: "done", IntentID: intentID})
		s.trigMu.Unlock()
	}
	s.Notify()
}

// NotifyFinding records that a worker reported a finding on intentID (summary),
// then wakes the planner — so the round spells out which intent found what.
func (s *taskState) NotifyFinding(intentID int64, summary string) {
	s.trigMu.Lock()
	s.pendingTriggers = append(s.pendingTriggers, dto.TaskTriggerEvent{Kind: "finding", IntentID: intentID, Detail: summary})
	s.trigMu.Unlock()
	s.Notify()
}

// NotifyGoal records that one OR MORE goals were added in a single set_goals call —
// by the human via the main agent — then wakes the planner, so the next round spells
// out "人新增了 N 个目标：…" instead of the planner having to spot new open goals in
// the overview. One call → one trigger event (set_goals 的一次批量算一条，不逐条刷屏).
// The event survives an early-returning terminal round (drain happens after the gate),
// so a set_goals that revives a done task still surfaces it once the task is running.
func (s *taskState) NotifyGoal(texts []string) {
	if len(texts) == 0 {
		return
	}
	s.trigMu.Lock()
	s.pendingTriggers = append(s.pendingTriggers, dto.TaskTriggerEvent{Kind: "goal", Goals: append([]string(nil), texts...)})
	s.trigMu.Unlock()
	s.Notify()
}

// NotifyHint records that one OR MORE hints were added in a single add_hint call —
// by the human via the main agent, or by cross-task orchestration — then wakes the
// planner, so the next round is told "人新增了 N 条战略提示：…" and looks at them
// directly instead of having to spot the new hint folded into the graph overview.
// One call → one trigger event (a batched add_hint counts as one, not one per hint).
func (s *taskState) NotifyHint(texts []string) {
	if len(texts) == 0 {
		return
	}
	s.trigMu.Lock()
	s.pendingTriggers = append(s.pendingTriggers, dto.TaskTriggerEvent{Kind: "hint", Hints: append([]string(nil), texts...)})
	s.trigMu.Unlock()
	s.Notify()
}

// NotifyGoalDeleted records that the human deleted a goal (via 总览的目标管理), then
// wakes the planner so the next round spells out which goal was removed. The event
// survives an early-returning terminal round (drain happens after the gate).
func (s *taskState) NotifyGoalDeleted(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	s.trigMu.Lock()
	s.pendingTriggers = append(s.pendingTriggers, dto.TaskTriggerEvent{Kind: "goal_deleted", Detail: text})
	s.trigMu.Unlock()
	s.Notify()
}

// NotifyGoalEdited records that the human edited a goal (via 总览的目标管理), then wakes
// the planner so the next round spells out the old→new change. The event survives an
// early-returning terminal round (drain happens after the gate).
func (s *taskState) NotifyGoalEdited(oldText, newText string) {
	oldText, newText = strings.TrimSpace(oldText), strings.TrimSpace(newText)
	if newText == "" {
		return
	}
	s.trigMu.Lock()
	s.pendingTriggers = append(s.pendingTriggers, dto.TaskTriggerEvent{Kind: "goal_edited", OldGoal: oldText, NewGoal: newText})
	s.trigMu.Unlock()
	s.Notify()
}

// NotifyCancelled records that the human deleted intentID (reason = 删除原因), then
// wakes the planner so the next round spells out which intent was removed and why.
// summary is the intent's text captured before deletion — needed for hard delete,
// where the node is gone by the time the planner reads the trigger. Applies to both
// soft (state='deleted') and hard (physical cascade) delete.
func (s *taskState) NotifyCancelled(intentID int64, summary, reason string) {
	if intentID > 0 {
		s.trigMu.Lock()
		s.pendingTriggers = append(s.pendingTriggers, dto.TaskTriggerEvent{Kind: "cancelled", IntentID: intentID, Summary: summary, Detail: reason})
		s.trigMu.Unlock()
	}
	s.Notify()
}

// DrainTriggers returns and clears the trigger events accumulated since the last round.
func (s *taskState) DrainTriggers() []dto.TaskTriggerEvent {
	s.trigMu.Lock()
	defer s.trigMu.Unlock()
	ev := s.pendingTriggers
	s.pendingTriggers = nil
	return ev
}
