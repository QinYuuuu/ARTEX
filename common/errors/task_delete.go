package errors

// TaskDeleteCommittedError distinguishes cleanup failure after the authoritative
// database commit. Callers must still publish deletion and stop the task runtime.
type TaskDeleteCommittedError struct{ Cause error }

func (e *TaskDeleteCommittedError) Error() string {
	return "task deletion committed; external cleanup incomplete: " + e.Cause.Error()
}
func (e *TaskDeleteCommittedError) Unwrap() error { return e.Cause }
