package llm

import (
	"errors"
	"fmt"

	"github.com/Autumn-27/artex/db"
)

type taskLLMError struct {
	taskID         string
	chainExhausted bool
	cause          error
}

func (e *taskLLMError) Error() string {
	if e.chainExhausted {
		return fmt.Sprintf("task %s LLM profile chain exhausted: %v", e.taskID, e.cause)
	}
	return e.cause.Error()
}

func (e *taskLLMError) Unwrap() error { return e.cause }

// IsTaskError reports a failure handled by the router. Replaying the whole
// worker operation could duplicate already delivered output.
func IsTaskError(err error) bool {
	var target *taskLLMError
	return errors.As(err, &target)
}

// IsChainExhausted identifies work blocked until its model chain changes.
func IsChainExhausted(err error) bool {
	var target *taskLLMError
	return errors.As(err, &target) && target.chainExhausted
}

// isQuotaExhaustedError is intentionally strict. A generic 429, auth error,
// network failure, or 5xx does not rotate providers; the response must explicitly
// identify quota, credits, billing balance, or payment exhaustion.
func isQuotaExhaustedError(err error) bool {
	return err != nil && IsQuotaExhaustedMessage(err.Error())
}

type taskLLMStreamHooks struct {
	current    func() (taskLLMSelection, error)
	exhaust    func(taskLLMSelection, error) (db.TaskLLMTransition, error)
	transition func(taskLLMSelection, db.TaskLLMTransition, error)
}

// streamHooks builds the failover/exhaustion callbacks shared by Stream and
// Complete: how to read the current profile selection, how to mark it quota
// exhausted, and how to emit a failover transition.
func (r *taskRouter) streamHooks() taskLLMStreamHooks {
	return taskLLMStreamHooks{
		current: r.current,
		exhaust: func(selection taskLLMSelection, cause error) (db.TaskLLMTransition, error) {
			taskNum, _ := parseTaskID(r.taskID)
			transition, err := r.models.taskStore.MarkTaskLLMProfileQuotaExhaustedAtRevision(taskNum, selection.profileID, selection.revision, cause.Error())
			if err != nil {
				return transition, err
			}
			if pt, getErr := r.models.taskStore.GetTask(taskNum); getErr == nil && pt != nil {
				r.syncTaskLLMState(pt)
			}
			return transition, nil
		},
		transition: func(selection taskLLMSelection, transition db.TaskLLMTransition, cause error) {
			r.emitTaskLLMTransition(selection.task, transition, cause)
		},
	}
}

// advance returns nil only when the request can be replayed on the latest
// chain. Once output has reached the caller, even a failed database write
// must prevent the worker from repeating the operation.
func (h taskLLMStreamHooks) advance(id string, selection taskLLMSelection, cause error, committed bool) error {
	change, err := h.exhaust(selection, cause)
	if err != nil {
		err = fmt.Errorf("mark profile quota exhausted after %v: %w", cause, err)
		if committed {
			return &taskLLMError{taskID: id, cause: err}
		}
		return err
	}
	if change.Advanced && !change.Stale && h.transition != nil {
		h.transition(selection, change, cause)
	}
	if committed || (!change.Stale && change.NextProfileID == nil) {
		return &taskLLMError{taskID: id, chainExhausted: change.ChainExhausted, cause: cause}
	}
	return nil
}
