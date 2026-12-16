package task

import (
	"fmt"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

// isQuotaExhaustedError is intentionally strict. A generic 429, auth error,
// network failure, or 5xx does not rotate providers; the response must explicitly
// identify quota, credits, billing balance, or payment exhaustion.
func isQuotaExhaustedError(err error) bool {
	return err != nil && llmclient.IsQuotaExhaustedMessage(err.Error())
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
			transition, err := r.store.MarkTaskLLMProfileQuotaExhaustedAtRevision(taskNum, selection.profileID, selection.revision, cause.Error())
			if err != nil {
				return transition, err
			}
			if pt, getErr := r.store.GetTask(taskNum); getErr == nil && pt != nil {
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
			return &apperrors.TaskLLMError{TaskID: id, Cause: err}
		}
		return err
	}
	if change.Advanced && !change.Stale && h.transition != nil {
		h.transition(selection, change, cause)
	}
	if committed || (!change.Stale && change.NextProfileID == nil) {
		return &apperrors.TaskLLMError{TaskID: id, ChainExhausted: change.ChainExhausted, Cause: cause}
	}
	return nil
}
