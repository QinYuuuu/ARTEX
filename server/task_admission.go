package server

import (
	"fmt"
	"log"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// resumeAdmissionMode preserves the original first-run mode across repeated
// admissions. Legacy queued rows have no queue_mode, so their graph decides.
func (s *TaskCoordinator) resumeAdmissionMode(t taskruntime.Handle) string {
	if t == nil {
		return "resume"
	}
	lifecycle := t.SnapshotLifecycle()
	if lifecycle.QueueMode == "bootstrap" {
		return "bootstrap"
	}
	if lifecycle.FirstRunAt == 0 && s.goals.NeedsInitialization(t.Info().ExplorationID) {
		return "bootstrap"
	}
	return "resume"
}

func (s *TaskCoordinator) occupiesConcurrencySlot(t taskruntime.Handle) bool {
	if t == nil {
		return false
	}
	id := t.TaskID()
	lifecycle := t.LifecycleState()
	if lifecycle.Queued || lifecycle.Paused || lifecycle.Terminal {
		return false
	}
	// Deletion temporarily pauses the Engine but has not committed yet. Preserve
	// the task's slot until PostgreSQL deletion succeeds; otherwise FIFO promotion
	// during the drain window could over-admit if deletion later aborts and the
	// persisted running task is restored.
	if s.engine.IsDeleting(id) {
		return true
	}
	return !s.engine.IsPaused(id) && (s.engine.ReadyForTask(t) || s.engine.ActiveLLMCalls(id) > 0)
}

func (s *TaskCoordinator) runningTaskCount(excludeID string) int {
	count := 0
	for _, task := range s.taskRegistry().Ordered() {
		if task.TaskID() != excludeID && s.occupiesConcurrencySlot(task) {
			count++
		}
	}
	return count
}

// admitTask is the single admission path for new, resumed, rerun and follow-up
// work. It atomically either starts the task or appends it to the persistent FIFO
// queue. mode is bootstrap for a freshly-created task and resume otherwise.
func (s *TaskCoordinator) admitTask(t taskruntime.Handle, mode string) (queued bool, err error) {
	return s.admitTaskWhen(t, mode, false)
}

// admitPausedTask is the task-control resume path. The paused precondition is
// checked under the same scheduler lock as admission so a concurrent pause,
// dequeue or FIFO promotion cannot leave database and Engine state divergent.
func (s *TaskCoordinator) admitPausedTask(t taskruntime.Handle) (queued bool, err error) {
	return s.admitTaskWhen(t, "resume", true)
}

func (s *TaskCoordinator) admitTaskWhen(t taskruntime.Handle, mode string, requirePaused bool) (queued bool, err error) {
	if t == nil {
		return false, fmt.Errorf("task not found")
	}
	id := t.TaskID()
	if mode != "bootstrap" {
		mode = "resume"
	}
	s.concMu.Lock()
	defer s.concMu.Unlock()
	// Delete installs its barrier under concMu as well. Re-resolve after acquiring
	// the lock so a request that captured a task pointer before successful deletion
	// cannot revive that stale handle after StopTask clears its Engine maps.
	current, exists := s.taskRegistry().LookupExact(id)
	if !exists || current != t || s.engine.IsDeleting(id) {
		return false, fmt.Errorf("task is being deleted")
	}
	if !s.engine.beginTaskOperation(id) {
		return false, fmt.Errorf("task is being deleted")
	}
	defer s.engine.decInflight(id)
	lifecycle := t.SnapshotLifecycle()
	if requirePaused {
		if dto.IsTaskTerminal(lifecycle.Status) {
			return false, fmt.Errorf("终态任务不能执行继续")
		}
		if !lifecycle.Paused {
			return false, fmt.Errorf("仅已暂停的任务可以继续")
		}
		mode = s.resumeAdmissionMode(t)
	}
	enabled, limit := s.settings.ConcurrencyLimit()
	state := taskruntime.AdmissionState{
		Lifecycle:    lifecycle,
		EnginePaused: s.engine.IsPaused(id),
		Started:      s.engine.Started(id),
		Ready:        s.engine.ReadyForTask(t),
		Limited:      enabled,
		Limit:        limit,
	}
	if lifecycle.Queued {
		// Repeated admissions preserve bootstrap, including legacy rows.
		switch lifecycle.QueueMode {
		case "bootstrap":
			mode = "bootstrap"
		case "":
			mode = s.resumeAdmissionMode(t)
		}
	}

	if state.CanWake() {
		mode = "resume"
	} else if enabled {
		state.ReadyBacklog = s.hasReadyQueuedTask(id)
		state.Running = s.runningTaskCount(id)
	}
	decision := state.Decide()
	shouldQueue := decision.Reason != taskruntime.AdmitNow

	// Install the execution barrier before reviving a terminal/paused task. Without
	// this ordering, its already-running worker loops can claim the newly-opened
	// intent in the gap between status=running and queued=true.
	if decision.Pause {
		s.engine.Pause(id, agent.Causef("queued_for_admission", "任务等待运行准入",
			"任务正在等待并发队列或准入状态提交，本次执行已停止；只有获得运行槽后才会重新领取意图"))
	}

	if err := taskruntime.ApplyAdmission(s.taskRegistry(), s.taskStorage(), id, lifecycle.Status, decision.Status, shouldQueue, mode, lifecycle.Queued); err != nil {
		if decision.ResumeOnFailure {
			s.engine.Resume(t)
		}
		return false, err
	}
	if lifecycle.Status == "timeout" && decision.Status == "running" {
		// ApplyTaskAdmission reset this timed-out run's persisted clock. Clear the
		// matching Engine gates before either parking it in FIFO or starting work;
		// otherwise the old settling flag would make every worker skip forever.
		s.engine.resetTimeoutRevival(id)
	}
	if shouldQueue {
		if !lifecycle.Queued {
			summary := fmt.Sprintf("已排队：达到并发上限 %d，等待空位后自动开始", limit)
			switch decision.Reason {
			case taskruntime.ModelUnavailable:
				summary = "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始"
			case taskruntime.ReadyBacklog:
				summary = "已排队：已有更早的任务等待运行，将按 FIFO 顺序自动开始"
			}
			s.engine.emitActivity(t.Info(), db.Activity{Worker: "system", Kind: "text", Summary: summary})
		}
		return true, nil
	}
	s.startAdmittedTask(t, mode)
	return false, nil
}

func (s *TaskCoordinator) hasReadyQueuedTask(excludeID string) bool {
	for _, task := range s.taskRegistry().Ordered() {
		lifecycle := task.LifecycleState()
		if task.TaskID() != excludeID && lifecycle.Queued && !lifecycle.Paused && !lifecycle.Terminal && s.engine.ReadyForTask(task) {
			return true
		}
	}
	return false
}

func (s *TaskCoordinator) startAdmittedTask(t taskruntime.Handle, mode string) {
	id := t.TaskID()
	if mode == "bootstrap" {
		_, finish, ok := s.life.users.Begin(s.ctx)
		if !ok {
			return
		}
		if !s.engine.beginTaskOperation(id) {
			finish()
			return
		}
		// A first-run task may have kept the Engine pause barrier while waiting
		// in the concurrency queue. Clear it only after operation admission, or
		// startTaskEngine's first execContextFor call would return a cancelled
		// context and silently strand the dequeued task.
		if s.engine.IsPaused(id) {
			s.engine.Resume(t)
		}
		go func() {
			defer finish()
			defer s.engine.decInflight(id)
			s.startTaskEngine(t)
		}()
		return
	}
	s.engine.Run(s.ctx, t)
	s.engine.Resume(t)
	// Run returns early for an already-started task. Explicitly ensure a timeout
	// coordinator exists after resume; resetTimeoutRevival cleared the completed
	// coordinator's marker and the next real call will stamp a fresh deadline.
	s.engine.startDeadlineCoordinator(s.ctx, t)
}

func (s *TaskCoordinator) reconcileConcurrency() {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	enabled, limit := s.settings.ConcurrencyLimit()

	// A task whose provider chain becomes unavailable cannot do useful work and
	// must not reserve a limited running slot forever. Park it persistently so a
	// later profile edit/recovery can re-enter through the same FIFO path.
	if enabled {
		for _, task := range s.taskRegistry().Ordered() {
			id := task.TaskID()
			lifecycle := task.LifecycleState()
			if lifecycle.Queued || lifecycle.Paused || s.engine.IsPaused(id) || s.engine.IsDeleting(id) ||
				lifecycle.Terminal || s.engine.ReadyForTask(task) || s.engine.ActiveLLMCalls(id) > 0 {
				continue
			}
			mode := s.resumeAdmissionMode(task)
			s.engine.Pause(id, agent.Causef("llm_unavailable_queued", "LLM 不可用，任务进入等待队列",
				"任务当前无法解析可运行的 Planner/Worker LLM，已释放并发槽；配置恢复后按队列顺序继续"))
			if err := taskruntime.Enqueue(s.taskRegistry(), s.taskStorage(), id, mode); err != nil {
				s.engine.Resume(task)
				log.Printf("[concurrency] task %s 因 LLM 不可用入队失败: %v", id, err)
				continue
			}
			s.engine.emitActivity(task.Info(), db.Activity{Worker: "system", Kind: "text",
				Summary: "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始"})
		}
	}

	queued := s.taskRegistry().PromotionCandidates()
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

// promoteQueuedTask runs under concMu. Only a committed promotion takes a slot.
func (s *TaskCoordinator) promoteQueuedTask(task taskruntime.Handle, limited bool) bool {
	// Terminal writers do not take concMu. Never use a terminal status as
	// the expected status for promotion. ApplyAdmission checks later races.
	lifecycle := task.SnapshotLifecycle()
	if !lifecycle.EligibleForPromotion() || (limited && !s.engine.ReadyForTask(task)) {
		return false
	}
	mode := lifecycle.QueueMode
	if mode != "bootstrap" && mode != "resume" {
		mode = s.resumeAdmissionMode(task)
	}
	id := task.TaskID()
	if !s.engine.beginTaskOperation(id) {
		return false
	}
	defer s.engine.decInflight(id)
	if err := taskruntime.ApplyAdmission(s.taskRegistry(), s.taskStorage(), id, lifecycle.Status, lifecycle.Status, false, mode, false); err != nil {
		return false
	}
	s.startAdmittedTask(task, mode)
	return true
}

// reviveTask 让一个已停下的任务重新跑起来:把终态(done/failed/timeout)拉回 running、
// 解除暂停,并(重)启动引擎循环 + 唤醒。已在 running 且未暂停的任务:只剩 Run 里的一次
// Notify,近乎无副作用。用于「主 agent set_goals 新增目标」和「重跑 blocked 意图」两处。
//
// 为什么必须显式复活:planner/worker 循环的终态门(engine.go)会吞掉普通 notify——光改
// 图 + Notify 唤不醒已判完成的任务;重启后终态任务的 goroutine 也可能已不在,故还要 Run。
func (s *TaskCoordinator) reviveTask(t taskruntime.Handle) {
	if t == nil {
		return
	}
	s.taskAdmission().Revive(t)
}
