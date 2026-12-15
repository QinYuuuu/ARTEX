package task

import (
	"errors"
	"fmt"
	"time"
)

// AdmissionCommit mirrors the values committed by an admission transition.
// The runtime applies them to the live handle only after the commit succeeds.
type AdmissionCommit struct {
	QueueMode   string
	QueuedAt    *time.Time
	CompletedAt *time.Time
	FirstRunAt  *time.Time
	DeadlineAt  *time.Time
}

// PauseStore persists a pause and returns the queue mode retained for resume.
type PauseStore interface {
	ApplyPause(id string) (queueMode string, err error)
}

// LifecycleStore persists lifecycle transitions without publishing them.
// Implementations translate their storage errors to ErrLifecycleConflict when
// the row was removed or its expected state changed concurrently.
type LifecycleStore interface {
	PauseStore
	ExecutionStore
	ApplyAdmission(id, expectedStatus, status string, queued bool, mode string, preservePosition bool) (AdmissionCommit, error)
	Enqueue(id, mode string) (queuedAt time.Time, committedMode string, err error)
}

// ExecutionStore limits running tasks to clock and status writes. Admission
// and pause operations belong to the coordinator.
type ExecutionStore interface {
	StampFirstRun(id string, timeoutSeconds int) (deadline *time.Time, err error)
	SetTerminalStatusGuarded(id, status string) (won bool, err error)
	SetStatus(id, status string) (terminal bool, err error)
}

// ErrLifecycleConflict reports that the persisted row was removed or changed
// before the transition committed. The runtime wraps it with the task ID.
var ErrLifecycleConflict = errors.New("task lifecycle changed")

// Preserve the existing client-facing message while retaining the store error.
type lifecycleConflictError struct {
	message string
	cause   error
}

func (e *lifecycleConflictError) Error() string { return e.message }
func (e *lifecycleConflictError) Unwrap() error { return e.cause }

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
func ApplyAdmission(r *Registry, store LifecycleStore, id, expectedStatus, status string, queued bool, mode string, preservePosition bool) error {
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
	defer r.LockStateChange()()
	committed, err := store.ApplyAdmission(id, expectedStatus, status, queued, mode, preservePosition)
	if errors.Is(err, ErrLifecycleConflict) {
		return &lifecycleConflictError{
			message: fmt.Sprintf("task %s lifecycle changed before admission (expected status %q)", id, expectedStatus),
			cause:   err,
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
func ApplyPause(r *Registry, store PauseStore, id string) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	defer r.LockStateChange()()
	mode, err := store.ApplyPause(id)
	if errors.Is(err, ErrLifecycleConflict) {
		return &lifecycleConflictError{message: fmt.Sprintf("task %s is unavailable for pause", id), cause: err}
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
func Enqueue(r *Registry, store LifecycleStore, id, mode string) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	if mode != "bootstrap" && mode != "resume" {
		return fmt.Errorf("invalid queue mode %q", mode)
	}
	defer r.LockStateChange()()
	queuedAt, committedMode, err := store.Enqueue(id, mode)
	if errors.Is(err, ErrLifecycleConflict) {
		return &lifecycleConflictError{message: fmt.Sprintf("task %s is unavailable for enqueue", id), cause: err}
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
func StampFirstRun(r *Registry, store ExecutionStore, id string, timeoutSeconds int) (int64, error) {
	if r == nil || store == nil {
		return 0, errExecutionUnavailable
	}
	defer r.LockStateChange()()
	deadline, err := store.StampFirstRun(id, timeoutSeconds)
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
func SetStatusGuarded(r *Registry, store ExecutionStore, id, status string) (won bool, err error) {
	if r == nil || store == nil {
		return false, errExecutionUnavailable
	}
	defer r.LockStateChange()()
	won, err = store.SetTerminalStatusGuarded(id, status)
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
func SetStatus(r *Registry, store ExecutionStore, id, status string) error {
	if r == nil || store == nil {
		return errExecutionUnavailable
	}
	defer r.LockStateChange()()
	terminal, err := store.SetStatus(id, status)
	if err != nil {
		return err
	}
	now := time.Now()
	publishLifecycle(r, id, func(state *Lifecycle) {
		state.Status = status
		if terminal {
			if state.CompletedAt.IsZero() {
				state.CompletedAt = now
			}
		} else {
			state.CompletedAt = time.Time{}
		}
	})
	return nil
}
