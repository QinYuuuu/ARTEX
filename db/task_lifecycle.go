package db

import "time"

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
	if d.db == nil {
		return state, ErrDBUninitialized
	}
	err := d.db.QueryRow(`UPDATE tasks
	SET status=$2,
	    completed_at=CASE
	        WHEN $2 IN ('done','failed','timeout') THEN COALESCE(completed_at, now())
	        ELSE NULL
	    END,
	    paused=false,
	    queued=$3,
	    queued_at=CASE
	        WHEN NOT $3 THEN NULL
	        WHEN $5 AND queued THEN COALESCE(queued_at, now())
	        ELSE now()
	    END,
	    queue_mode=CASE
	        WHEN NOT $3 THEN ''
	        WHEN ($5 AND queued AND queue_mode='bootstrap') OR $4='bootstrap' THEN 'bootstrap'
	        ELSE 'resume'
	    END,
	    first_run_at=CASE
	        WHEN $6='timeout' AND $2 NOT IN ('done','failed','timeout') THEN NULL
	        ELSE first_run_at
	    END,
	    deadline_at=CASE
	        WHEN $6='timeout' AND $2 NOT IN ('done','failed','timeout') THEN NULL
	        ELSE deadline_at
	    END
	WHERE id=$1 AND deleted_at IS NULL AND status=$6
	RETURNING queued_at, queue_mode, completed_at, first_run_at, deadline_at`, id, status, queued, mode, preservePosition, expectedStatus).Scan(&state.QueuedAt, &state.QueueMode, &state.CompletedAt, &state.FirstRunAt, &state.DeadlineAt)
	return state, err
}

// ApplyTaskPause removes a live task from the queue while retaining its mode.
func (d *taskStoreImpl) ApplyTaskPause(id int64) (string, error) {
	if d.db == nil {
		return "", ErrDBUninitialized
	}
	var mode string
	err := d.db.QueryRow(`UPDATE tasks
		SET paused=true, queued=false, queued_at=NULL
		WHERE id=$1 AND deleted_at IS NULL AND paused=false
		  AND status NOT IN ('done','failed','timeout')
		RETURNING COALESCE(queue_mode,'')`, id).Scan(&mode)
	return mode, err
}

// EnqueueTask returns the committed FIFO position and queue mode.
func (d *taskStoreImpl) EnqueueTask(id int64, mode string) (time.Time, string, error) {
	if d.db == nil {
		return time.Time{}, "", ErrDBUninitialized
	}
	var queuedAt time.Time
	var committedMode string
	err := d.db.QueryRow(`UPDATE tasks
		SET queued=true,
		    queued_at=CASE WHEN queued THEN COALESCE(queued_at, now()) ELSE now() END,
		    queue_mode=CASE
		        WHEN queue_mode='bootstrap' OR $2='bootstrap' THEN 'bootstrap'
		        ELSE 'resume'
		    END
		WHERE id=$1 AND deleted_at IS NULL
		RETURNING queued_at, queue_mode`, id, mode).Scan(&queuedAt, &committedMode)
	return queuedAt, committedMode, err
}
