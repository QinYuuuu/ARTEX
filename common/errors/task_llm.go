package errors

import (
	"errors"
	"fmt"
)

// TaskLLMError marks a model failure already handled by the task router.
type TaskLLMError struct {
	TaskID         string
	ChainExhausted bool
	Cause          error
}

func (e *TaskLLMError) Error() string {
	if e.ChainExhausted {
		return fmt.Sprintf("task %s LLM profile chain exhausted: %v", e.TaskID, e.Cause)
	}
	return e.Cause.Error()
}

func (e *TaskLLMError) Unwrap() error { return e.Cause }

// IsTaskLLMError reports a failure handled by the router. Replaying the whole
// worker operation could duplicate already delivered output.
func IsTaskLLMError(err error) bool {
	var target *TaskLLMError
	return errors.As(err, &target)
}

// IsTaskChainExhausted identifies work blocked until its model chain changes.
func IsTaskChainExhausted(err error) bool {
	var target *TaskLLMError
	return errors.As(err, &target) && target.ChainExhausted
}
