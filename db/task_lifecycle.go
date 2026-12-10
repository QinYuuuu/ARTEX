package db

import (
	"context"
	"time"
)

// TaskAdmissionState contains the values committed by an admission transition.
// The caller publishes these to its in-memory task only after the write succeeds.
type TaskAdmissionState struct {
	QueuedAt    *time.Time
	QueueMode   string
	CompletedAt *time.Time
	FirstRunAt  *time.Time
	DeadlineAt  *time.Time
}

// ApplyTaskAdmission conditionally commits a transition from expectedStatus.
// sql.ErrNoRows means the task was deleted or its status changed concurrently.
func (d *taskStoreImpl) ApplyTaskAdmission(id int64, status string, queued bool, mode string, preservePosition bool, expectedStatus string) (TaskAdmissionState, error) {
	var state TaskAdmissionState
	core, err := d.core()
	if err != nil {
		return state, err
	}
	ctx := context.Background()
	err = core.NewUpdate().Table("tasks").
		Set("status = ?", status).
		Set("completed_at = CASE WHEN ? IN ('done','failed','timeout') THEN COALESCE(completed_at, now()) ELSE NULL END", status).
		Set("paused = false").Set("queued = ?", queued).
		Set(`queued_at = CASE WHEN NOT ? THEN NULL
			WHEN ? AND queued THEN COALESCE(queued_at, now()) ELSE now() END`, queued, preservePosition).
		Set(`queue_mode = CASE WHEN NOT ? THEN ''
			WHEN (? AND queued AND queue_mode = 'bootstrap') OR ? = 'bootstrap' THEN 'bootstrap'
			ELSE 'resume' END`, queued, preservePosition, mode).
		Set("first_run_at = CASE WHEN ? = 'timeout' AND ? NOT IN ('done','failed','timeout') THEN NULL ELSE first_run_at END", expectedStatus, status).
		Set("deadline_at = CASE WHEN ? = 'timeout' AND ? NOT IN ('done','failed','timeout') THEN NULL ELSE deadline_at END", expectedStatus, status).
		Where("id = ?", id).Where("deleted_at IS NULL").Where("status = ?", expectedStatus).
		Returning("queued_at, queue_mode, completed_at, first_run_at, deadline_at").Scan(ctx, &state)
	return state, err
}

// ApplyTaskPause removes a live task from the queue while retaining its mode.
func (d *taskStoreImpl) ApplyTaskPause(id int64) (string, error) {
	core, err := d.core()
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	var mode string
	err = core.NewUpdate().Table("tasks").Set("paused = true").Set("queued = false").Set("queued_at = NULL").
		Where("id = ?", id).Where("deleted_at IS NULL").Where("paused = false").
		Where("status NOT IN ('done','failed','timeout')").
		Returning("COALESCE(queue_mode, '')").Scan(ctx, &mode)
	return mode, err
}

// EnqueueTask returns the committed FIFO position and queue mode.
func (d *taskStoreImpl) EnqueueTask(id int64, mode string) (time.Time, string, error) {
	core, err := d.core()
	if err != nil {
		return time.Time{}, "", err
	}
	ctx := context.Background()
	var queuedAt time.Time
	var committedMode string
	err = core.NewUpdate().Table("tasks").Set("queued = true").
		Set("queued_at = CASE WHEN queued THEN COALESCE(queued_at, now()) ELSE now() END").
		Set("queue_mode = CASE WHEN queue_mode = 'bootstrap' OR ? = 'bootstrap' THEN 'bootstrap' ELSE 'resume' END", mode).
		Where("id = ?", id).Where("deleted_at IS NULL").
		Returning("queued_at, queue_mode").Scan(ctx, &queuedAt, &committedMode)
	return queuedAt, committedMode, err
}
