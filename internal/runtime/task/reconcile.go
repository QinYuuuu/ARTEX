package task

import (
	"log"

	apperrors "github.com/Autumn-27/artex/common/errors"
)

// Reconcile parks unavailable tasks and fills free slots in FIFO order.
// Call it outside the admission lock, including when reacting to a pause.
func (s *scheduler) Reconcile() {
	s.Runs.Registry.WithAdmission(s.reconcileLocked)
}

func (s *scheduler) reconcileLocked() {
	enabled, limit := s.Settings.ConcurrencyLimit()

	// A task whose provider chain becomes unavailable cannot do useful work and
	// must not reserve a limited running slot forever. Park it persistently so a
	// later profile edit/recovery can re-enter through the same FIFO path.
	if enabled {
		for _, task := range s.Runs.Registry.Ordered() {
			id := task.TaskID()
			lifecycle := task.LifecycleState()
			if lifecycle.Queued || lifecycle.Paused || s.Runs.IsPaused(id) || s.Runs.IsDeleting(id) ||
				lifecycle.Terminal || s.engine.ReadyForTask(task) || s.Runs.ActiveLLMCalls(id) > 0 {
				continue
			}
			mode := s.resumeAdmissionMode(task)
			s.Runs.Pause(id, &apperrors.AbortCause{
				Code: "llm_unavailable_queued", Short: "LLM 不可用，任务进入等待队列",
				Text: "任务当前无法解析可运行的 Planner/Worker LLM，已释放并发槽；配置恢复后按队列顺序继续",
			})
			if err := enqueue(s.Runs.Registry, s.Store, id, mode); err != nil {
				s.Runs.Resume(task)
				log.Printf("[concurrency] task %s 因 LLM 不可用入队失败: %v", id, err)
				continue
			}
			s.emitQueued(task, modelUnavailable, limit)
		}
	}

	queued := s.Runs.Registry.PromotionCandidates()
	slots := len(queued)
	if enabled {
		slots = limit - s.runningTaskCount("")
	}
	for _, task := range queued {
		if slots <= 0 {
			break
		}
		if s.promoteQueuedTask(task, enabled) {
			slots--
		}
	}
}

// promoteQueuedTask runs under the admission lock. Only a committed promotion takes a slot.
func (s *scheduler) promoteQueuedTask(task Handle, limited bool) bool {
	// Terminal writers do not take the admission lock. Never use a terminal status as
	// the expected status for promotion. applyAdmission checks later races.
	lifecycle := task.SnapshotLifecycle()
	if !lifecycle.EligibleForPromotion() || (limited && !s.engine.ReadyForTask(task)) {
		return false
	}
	mode := lifecycle.QueueMode
	if mode != "bootstrap" && mode != "resume" {
		mode = s.resumeAdmissionMode(task)
	}
	id := task.TaskID()
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return false
	}
	defer release()
	if err := applyAdmission(s.Runs.Registry, s.Store, id, lifecycle.Status, lifecycle.Status, false, mode, false); err != nil {
		return false
	}
	s.startAdmittedTask(task, mode)
	return true
}
