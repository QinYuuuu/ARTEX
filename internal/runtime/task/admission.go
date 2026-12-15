package task

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
)

// scheduler coordinates admission, FIFO promotion and deletion for the live
// registry. Runs supplies the registry and application lifetime shared by the
// task loops. Every entry point uses the registry's admission lock.
type scheduler struct {
	Context   context.Context
	Runs      *runState
	engine    Engine
	Store     db.TaskStore
	Settings  component.Settings
	Goals     component.TaskGoals
	Events    *explorationruntime.Publisher
	Deadlines *deadlines
}

// resumeAdmissionMode preserves the original first-run mode across repeated
// admissions. Legacy queued rows have no queue_mode, so their graph decides.
func (s *scheduler) resumeAdmissionMode(t Handle) string {
	if t == nil {
		return "resume"
	}
	lifecycle := t.SnapshotLifecycle()
	if lifecycle.QueueMode == "bootstrap" {
		return "bootstrap"
	}
	if lifecycle.FirstRunAt == 0 && s.Goals.NeedsInitialization(t.Info().ExplorationID) {
		return "bootstrap"
	}
	return "resume"
}

func (s *scheduler) occupiesConcurrencySlot(t Handle) bool {
	if t == nil {
		return false
	}
	id := t.TaskID()
	lifecycle := t.LifecycleState()
	if lifecycle.Queued || lifecycle.Paused || lifecycle.Terminal {
		return false
	}
	// Deletion temporarily pauses execution but has not committed yet. Preserve
	// the task's slot until PostgreSQL deletion succeeds; otherwise FIFO promotion
	// during the drain window could over-admit if deletion later aborts and the
	// persisted running task is restored.
	if s.Runs.IsDeleting(id) {
		return true
	}
	return !s.Runs.IsPaused(id) && (s.engine.ReadyForTask(t) || s.Runs.ActiveLLMCalls(id) > 0)
}

func (s *scheduler) runningTaskCount(excludeID string) int {
	count := 0
	for _, task := range s.Runs.Registry.Ordered() {
		if task.TaskID() != excludeID && s.occupiesConcurrencySlot(task) {
			count++
		}
	}
	return count
}

// Admit is the single admission path for new, resumed, rerun and follow-up
// work. It atomically either starts the task or appends it to the persistent FIFO
// queue. mode is bootstrap for a freshly-created task and resume otherwise.
func (s *scheduler) Admit(t Handle, mode string) (queued bool, err error) {
	return s.admit(t, mode, nil)
}

// ResumePaused is the task-control resume path. The paused precondition is
// checked under the same scheduler lock as admission so a concurrent pause,
// dequeue or FIFO promotion cannot leave database and runtime state divergent.
func (s *scheduler) ResumePaused(t Handle, validate func(LifecycleState) error) (queued bool, err error) {
	if validate == nil {
		return false, errExecutionUnavailable
	}
	return s.admit(t, "resume", validate)
}

func (s *scheduler) admit(t Handle, mode string, validate func(LifecycleState) error) (queued bool, err error) {
	if t == nil {
		return false, errors.New("task not found")
	}
	id := t.TaskID()
	if mode != "bootstrap" {
		mode = "resume"
	}
	s.Runs.Registry.WithAdmission(func() {
		queued, err = s.admitLocked(t, id, mode, validate)
	})
	return queued, err
}

func (s *scheduler) admitLocked(t Handle, id, mode string, validate func(LifecycleState) error) (bool, error) {
	// A deletion may have completed while waiting for admission. Even if the ID
	// is back in the registry after restore, the captured handle is stale.
	if current, _ := s.Runs.Registry.LookupExact(id); current != t || s.Runs.IsDeleting(id) {
		return false, errors.New("task is being deleted")
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return false, errors.New("task is being deleted")
	}
	defer release()
	lifecycle := t.SnapshotLifecycle()
	if validate != nil {
		if err := validate(lifecycle.controlState()); err != nil {
			return false, err
		}
		mode = s.resumeAdmissionMode(t)
	}
	enabled, limit := s.Settings.ConcurrencyLimit()
	state := admissionState{
		Lifecycle:    lifecycle,
		EnginePaused: s.Runs.IsPaused(id),
		Started:      s.Runs.Started(id),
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
	shouldQueue := decision.Reason != admitNow

	// Install the execution barrier before reviving a terminal/paused task. Without
	// this ordering, its already-running worker loops can claim the newly-opened
	// intent in the gap between status=running and queued=true.
	if decision.Pause {
		s.Runs.Pause(id, &apperrors.AbortCause{
			Code: "queued_for_admission", Short: "任务等待运行准入",
			Text: "任务正在等待并发队列或准入状态提交，本次执行已停止；只有获得运行槽后才会重新领取意图",
		})
	}

	if err := applyAdmission(s.Runs.Registry, s.Store, id, lifecycle.Status, decision.Status, shouldQueue, mode, lifecycle.Queued); err != nil {
		if decision.ResumeOnFailure {
			s.Runs.Resume(t)
		}
		return false, err
	}
	if lifecycle.Status == "timeout" && decision.Status == "running" {
		// ApplyTaskAdmission reset this timed-out run's persisted clock. Clear the
		// matching deadline gates before either parking it in FIFO or starting work;
		// otherwise the old settling flag would make every worker skip forever.
		s.Deadlines.Reset(id)
	}
	if shouldQueue {
		if !lifecycle.Queued {
			s.emitQueued(t, decision.Reason, limit)
		}
		return true, nil
	}
	s.startAdmittedTask(t, mode)
	return false, nil
}

func (s *scheduler) emitQueued(t Handle, reason queueReason, limit int) {
	summary := fmt.Sprintf("已排队：达到并发上限 %d，等待空位后自动开始", limit)
	switch reason {
	case modelUnavailable:
		summary = "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始"
	case readyBacklog:
		summary = "已排队：已有更早的任务等待运行，将按 FIFO 顺序自动开始"
	}
	s.Events.Emit(t.Info(), dto.ActivityEvent{Worker: "system", Kind: "text", Summary: summary})
}

func (s *scheduler) hasReadyQueuedTask(excludeID string) bool {
	for _, task := range s.Runs.Registry.Ordered() {
		lifecycle := task.LifecycleState()
		if task.TaskID() != excludeID && lifecycle.Queued && !lifecycle.Paused && !lifecycle.Terminal && s.engine.ReadyForTask(task) {
			return true
		}
	}
	return false
}

// BeginDelete serializes the delete barrier with pause, resume, admission,
// and FIFO reconciliation. Every lifecycle path rechecks deleting after taking
// the admission lock, so none can commit a contradictory state once this returns.
func (s *scheduler) BeginDelete(taskID string) bool {
	var started bool
	s.Runs.Registry.WithAdmission(func() { started = s.Runs.BeginDelete(taskID) })
	return started
}

// AbortDelete restores the execution barrier from the committed task row,
// not from the in-memory state observed before deletion began. Keeping the task
// paused on an unreadable row is conservative: a later explicit resume can
// safely recover it without allowing work to escape an uncertain delete.
func (s *scheduler) AbortDelete(taskID string) {
	s.Runs.Registry.WithAdmission(func() { s.abortDeleteLocked(taskID) })
}

func (s *scheduler) abortDeleteLocked(taskID string) {
	keepPaused := true
	if id, err := strconv.ParseInt(taskID, 10, 64); err == nil && s.Store != nil {
		if persisted, getErr := s.Store.GetTask(id); getErr == nil && persisted != nil {
			keepPaused = persisted.Paused || persisted.Queued
		} else if task, ok := s.Runs.Registry.LookupExact(taskID); ok {
			state := task.LifecycleState()
			keepPaused = state.Paused || state.Queued
			if getErr != nil {
				log.Printf("[task-delete] task %s 读取持久状态失败，使用内存状态恢复屏障: %v", taskID, getErr)
			}
		} else if getErr == nil {
			// The request targeted a task that does not exist. Do not retain a
			// synthetic pause entry after releasing its temporary delete barrier.
			keepPaused = false
		}
	}
	s.Runs.AbortDelete(taskID, keepPaused)
}
