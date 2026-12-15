package task

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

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

func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// publishLifecycle reads and rewrites the handle lifecycle while the caller
// holds the registry state-change lock. The handle keeps its own lock.
func publishLifecycle(r *Registry, id string, update func(*Lifecycle)) {
	if r == nil || update == nil {
		return
	}
	r.Write(func(w Writer) {
		handle := w.Get(id)
		if handle == nil {
			return
		}
		state := handle.Lifecycle()
		update(&state)
		handle.ApplyLifecycle(state)
	})
}

// ApplyAdmission commits the scheduler-controlled lifecycle fields and then
// publishes them to the live handle. Keeping status, paused and queue metadata
// in one commit prevents a failed resume from leaving a half-revived task.
func ApplyAdmission(r *Registry, store db.TaskStore, id, expectedStatus, status string, queued bool, mode string, preservePosition bool) error {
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
	defer r.LockStateChange()()
	committed, err := store.ApplyTaskAdmission(n, status, queued, mode, preservePosition, expectedStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return &lifecycleConflictError{
			message: fmt.Sprintf("task %s lifecycle changed before admission (expected status %q)", id, expectedStatus),
		}
	}
	if err != nil {
		return err
	}
	publishLifecycle(r, id, func(state *Lifecycle) {
		state.Status = status
		state.Paused = false
		state.Queued = queued
		state.QueueMode = committed.QueueMode
		state.QueuedAt = timeOrZero(committed.QueuedAt)
		state.CompletedAt = timeOrZero(committed.CompletedAt)
		state.FirstRunAt = timeOrZero(committed.FirstRunAt)
		state.DeadlineAt = timeOrZero(committed.DeadlineAt)
	})
	return nil
}

// ApplyPause persists a user pause and publishes it to the live handle. The
// queue mode is retained so resuming a never-run bootstrap task still performs
// goal decomposition, while a later enqueue receives a fresh FIFO position.
func ApplyPause(r *Registry, store db.TaskStore, id string) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	defer r.LockStateChange()()
	mode, err := store.ApplyTaskPause(n)
	if errors.Is(err, sql.ErrNoRows) {
		return &lifecycleConflictError{message: fmt.Sprintf("task %s is unavailable for pause", id)}
	}
	if err != nil {
		return err
	}
	publishLifecycle(r, id, func(state *Lifecycle) {
		state.Paused = true
		state.Queued = false
		state.QueuedAt = time.Time{}
		state.QueueMode = mode
	})
	return nil
}

// Enqueue persists the concurrency hold and publishes the committed FIFO
// position to the live handle.
func Enqueue(r *Registry, store db.TaskStore, id, mode string) error {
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
	defer r.LockStateChange()()
	queuedAt, committedMode, err := store.EnqueueTask(n, mode)
	if errors.Is(err, sql.ErrNoRows) {
		return &lifecycleConflictError{message: fmt.Sprintf("task %s is unavailable for enqueue", id)}
	}
	if err != nil {
		return err
	}
	publishLifecycle(r, id, func(state *Lifecycle) {
		state.QueuedAt = queuedAt
		state.Queued = true
		state.QueueMode = committedMode
	})
	return nil
}

// StampFirstRun stamps the first real run and its absolute deadline, then
// mirrors the deadline on the live handle. The store is idempotent, so a
// restart keeps the original clock.
func StampFirstRun(r *Registry, store db.TaskStore, id string, timeoutSeconds int) (int64, error) {
	if r == nil || store == nil {
		return 0, errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, err
	}
	defer r.LockStateChange()()
	deadline, err := store.StampFirstRun(n, timeoutSeconds)
	if err != nil {
		return 0, err
	}
	var deadlineUnix int64
	if deadline != nil {
		deadlineUnix = deadline.Unix()
	}
	now := time.Now()
	publishLifecycle(r, id, func(state *Lifecycle) {
		if state.FirstRunAt.IsZero() {
			state.FirstRunAt = now
		}
		state.DeadlineAt = timeOrZero(deadline)
	})
	return deadlineUnix, nil
}

// SetStatusGuarded commits a terminal status only when no other terminal
// writer won, then publishes the won status to the live handle.
func SetStatusGuarded(r *Registry, store db.TaskStore, id, status string) (won bool, err error) {
	if r == nil || store == nil {
		return false, errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return false, err
	}
	defer r.LockStateChange()()
	won, err = store.SetTerminalStatusGuarded(n, status)
	if err != nil || !won {
		return won, err
	}
	now := time.Now()
	publishLifecycle(r, id, func(state *Lifecycle) {
		state.Status = status
		if state.CompletedAt.IsZero() {
			state.CompletedAt = now
		}
	})
	return true, nil
}

// SetStatus persists a lifecycle status and mirrors the database's
// completed_at rule on the live handle without a reload.
func SetStatus(r *Registry, store db.TaskStore, id, status string) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return err
	}
	defer r.LockStateChange()()
	err = store.SetStatus(n, status)
	if err != nil {
		return err
	}
	now := time.Now()
	publishLifecycle(r, id, func(state *Lifecycle) {
		state.Status = status
		if dto.IsTaskTerminal(status) {
			if state.CompletedAt.IsZero() {
				state.CompletedAt = now
			}
		} else {
			state.CompletedAt = time.Time{}
		}
	})
	return nil
}
