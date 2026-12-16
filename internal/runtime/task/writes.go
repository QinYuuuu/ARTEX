package task

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// ErrLifecycleConflict reports that the persisted row was removed or changed
// before the transition committed. The runtime wraps it with the task ID.
var ErrLifecycleConflict = errors.New("task lifecycle changed")

// Preserve the client-facing message and the runtime conflict category.
type lifecycleConflictError struct {
	message string
}

func (e *lifecycleConflictError) Error() string { return e.message }
func (e *lifecycleConflictError) Unwrap() error { return ErrLifecycleConflict }

// publishLifecycle applies only the committed fields while the caller holds
// the state-change lock. Membership stays fixed throughout the handle update.
func publishLifecycle(r *taskRegistry, id string, update func(*LifecycleSnapshot)) {
	r.write(func(w registryWriter) {
		if handle := w.Get(id); handle != nil {
			handle.updateLifecycle(update)
		}
	})
}

// applyAdmission commits the scheduler-controlled lifecycle fields and then
// publishes them to the live handle. Keeping status, paused and queue metadata
// in one commit prevents a failed resume from leaving a half-revived task.
func applyAdmission(r *taskRegistry, store db.TaskStore, id, expectedStatus, status string, queued bool, mode string, preservePosition bool) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	if queued {
		if mode != "bootstrap" && mode != "resume" {
			return fmt.Errorf("invalid queue mode %q", mode)
		}
	} else {
		mode = ""
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	return r.withStateChange(func() error {
		committed, err := store.ApplyTaskAdmission(n, status, queued, mode, preservePosition, expectedStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return &lifecycleConflictError{
				message: fmt.Sprintf("task %s lifecycle changed before admission (expected status %q)", id, expectedStatus),
			}
		}
		if err != nil {
			return err
		}
		publishLifecycle(r, id, func(state *LifecycleSnapshot) {
			state.Status = status
			state.Paused = false
			state.Queued = queued
			state.QueueMode = committed.QueueMode
			state.QueuedAt = dto.TaskQueueUnixNano(committed.QueuedAt)
			state.CompletedAt = dto.TaskUnixSeconds(committed.CompletedAt)
			state.FirstRunAt = dto.TaskUnixSeconds(committed.FirstRunAt)
			state.DeadlineAt = dto.TaskUnixSeconds(committed.DeadlineAt)
		})
		return nil
	})
}

// applyPause persists a user pause and publishes it to the live handle. The
// queue mode is retained so resuming a never-run bootstrap task still performs
// goal decomposition, while a later enqueue receives a fresh FIFO position.
func applyPause(r *taskRegistry, commit func(int64) (string, error), id string) error {
	if r == nil || commit == nil {
		return errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	return r.withStateChange(func() error {
		mode, err := commit(n)
		if errors.Is(err, sql.ErrNoRows) {
			return &lifecycleConflictError{message: fmt.Sprintf("task %s is unavailable for pause", id)}
		}
		if err != nil {
			return err
		}
		publishLifecycle(r, id, func(state *LifecycleSnapshot) {
			state.Paused = true
			state.Queued = false
			state.QueuedAt = 0
			state.QueueMode = mode
		})
		return nil
	})
}

// enqueue persists the concurrency hold and publishes the committed FIFO
// position to the live handle.
func enqueue(r *taskRegistry, store db.TaskStore, id, mode string) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	if mode != "bootstrap" && mode != "resume" {
		return fmt.Errorf("invalid queue mode %q", mode)
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	return r.withStateChange(func() error {
		queuedAt, committedMode, err := store.EnqueueTask(n, mode)
		if errors.Is(err, sql.ErrNoRows) {
			return &lifecycleConflictError{message: fmt.Sprintf("task %s is unavailable for enqueue", id)}
		}
		if err != nil {
			return err
		}
		publishLifecycle(r, id, func(state *LifecycleSnapshot) {
			state.QueuedAt = dto.TaskQueueUnixNano(&queuedAt)
			state.Queued = true
			state.QueueMode = committedMode
		})
		return nil
	})
}

// stampFirstRun stamps the first real run and its absolute deadline, then
// mirrors the deadline on the live handle. The store is idempotent, so a
// restart keeps the original clock.
func stampFirstRun(r *taskRegistry, store db.TaskStore, id string, timeoutSeconds int) (int64, error) {
	if r == nil || store == nil {
		return 0, errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, err
	}
	var deadline int64
	err = r.withStateChange(func() error {
		firstRunAt, deadlineAt, err := store.StampFirstRun(n, timeoutSeconds)
		if err != nil {
			return err
		}
		deadline = dto.TaskUnixSeconds(deadlineAt)
		publishLifecycle(r, id, func(state *LifecycleSnapshot) {
			state.FirstRunAt = dto.TaskUnixSeconds(&firstRunAt)
			state.DeadlineAt = deadline
		})
		return nil
	})
	return deadline, err
}

// setStatusGuarded commits a terminal status only when no other terminal
// writer won, then publishes the won status to the live handle.
func setStatusGuarded(r *taskRegistry, store db.TaskStore, id, status string) (won bool, err error) {
	if r == nil || store == nil {
		return false, errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return false, err
	}
	err = r.withStateChange(func() error {
		committed, completedAt, err := store.SetTerminalStatusGuarded(n, status)
		won = committed
		if err != nil || !committed {
			return err
		}
		publishLifecycle(r, id, func(state *LifecycleSnapshot) {
			state.Status = status
			state.CompletedAt = dto.TaskUnixSeconds(&completedAt)
		})
		return nil
	})
	return won, err
}

// setStatus publishes the completion time returned by the status write.
func setStatus(r *taskRegistry, store db.TaskStore, id, status string) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	return r.withStateChange(func() error {
		completedAt, err := store.SetStatus(n, status)
		if err != nil {
			return err
		}
		publishLifecycle(r, id, func(state *LifecycleSnapshot) {
			state.Status = status
			state.CompletedAt = dto.TaskUnixSeconds(completedAt)
		})
		return nil
	})
}
