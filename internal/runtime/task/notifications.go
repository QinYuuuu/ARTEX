package task

import (
	"strings"

	"github.com/Autumn-27/artex/common/dto"
)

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
