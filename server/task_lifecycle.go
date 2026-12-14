package server

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (s *TaskCoordinator) taskExecution(ctx context.Context) taskruntime.Execution {
	return taskruntime.Execution{
		Context:     ctx,
		Runner:      s.engine,
		Storage:     s.taskStorage(),
		Admission:   s.taskAdmission(),
		Engine:      taskEngineControl{s: s},
		Scheduler:   taskScheduler{s: s},
		BeginDelete: s.beginTaskDelete,
		AbortDelete: s.abortTaskDelete,
		Drain:       s.taskDrain(),
		EvictAgents: s.modelRuntime().EvictTask,
	}
}

func (e *Engine) RunHandle(ctx context.Context, h taskruntime.Handle) {
	e.Run(ctx, taskHandle(h))
}

func (s *TaskCoordinator) taskDrain() taskruntime.Drain {
	return taskruntime.Drain{
		CancelChat: func(id string) { s.chatTurns.Cancel(id, agent.AbortTaskDeleted) },
		PauseChat:  func(id string) { s.chatTurns.Cancel(id, agent.AbortChatPausedWithTask) },
		WaitIdle:   s.waitTaskQuiescent,
		SideQuestions: func(ctx context.Context, id string) error {
			if s.sideMaintenance == nil {
				return nil
			}
			return s.sideMaintenance.DrainTask(ctx, id)
		},
	}
}

func (s *TaskCoordinator) taskAdmission() taskruntime.Admission {
	return taskruntime.Admission{
		Prepare: func(h taskruntime.Handle, text string, first bool) {
			task := taskHandle(h)
			s.seed(task, text)
			if first {
				s.seedFirstIntent(task)
			}
		},
		Admit: func(h taskruntime.Handle, mode string) (bool, error) {
			return s.admitTask(taskHandle(h), mode)
		},
		ResumePaused: func(h taskruntime.Handle) (bool, error) {
			return s.admitPausedTask(taskHandle(h))
		},
	}
}

// BeginOperation reserves an in-flight slot until the caller releases it.
func (e *Engine) BeginOperation(id string) (func(), bool) {
	if !e.beginTaskOperation(id) {
		return nil, false
	}
	return func() { e.decInflight(id) }, true
}

// createTaskWithParent commits one task and publishes its handle atomically
// with the active selection. Company association uses the shared company lock.
func (s *TaskCoordinator) createTaskWithParent(description, goal, parent string, opts db.TaskCreateOptions) (*Task, error) {
	handle, err := s.taskRegistry().CommitCreation(len(opts.CompanyIDs) > 0, func() (taskruntime.Handle, error) {
		h, err := s.taskStorage().insert(description, goal, opts)
		if err != nil {
			return nil, err
		}
		// Info() may be read as soon as the registry publishes the handle.
		if parent != "" {
			taskHandle(h).ParentRef = parent
		}
		return h, nil
	})
	return taskHandle(handle), err
}

// beginTaskDelete serializes the delete barrier with pause, resume, admission,
// and FIFO reconciliation. Every lifecycle path rechecks deleting after taking
// concMu, so none can commit a contradictory state once this returns.
func (s *TaskCoordinator) beginTaskDelete(taskID string) bool {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	if s.engine.IsDeleting(taskID) {
		return false
	}
	return s.engine.BeginDelete(taskID)
}

// abortTaskDelete restores the execution barrier from the committed task row,
// not from the in-memory state observed before deletion began. Keeping the task
// paused on an unreadable row is conservative: a later explicit resume can
// safely recover it without allowing work to escape an uncertain delete.
func (s *TaskCoordinator) abortTaskDelete(taskID string) {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	keepPaused := true
	if id, err := strconv.ParseInt(taskID, 10, 64); err == nil && s.taskStore != nil {
		if persisted, getErr := s.taskStore.GetTask(id); getErr == nil && persisted != nil {
			keepPaused = persisted.Paused || persisted.Queued
		} else if task, ok := lookupTask(s.taskRegistry(), taskID); ok {
			state := task.state.SnapshotLifecycle()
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
	s.engine.AbortDelete(taskID, keepPaused)
}

func (s *TaskCoordinator) waitTaskQuiescent(ctx context.Context, taskID string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		chatBusy := s.chatTurns.Busy(taskID)
		if s.engine.inflightCount(taskID) == 0 && !chatBusy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
