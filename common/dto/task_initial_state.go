package dto

// TaskInitialState supplies the same values for a newly created or restored task.
type TaskInitialState struct {
	Info      TaskInfo
	Lifecycle TaskLifecycle
	LLM       TaskLLMState
}

// TaskLifecycle keeps FIFO positions in Unix nanoseconds. Other timestamps
// use Unix seconds. Zero means unset.
type TaskLifecycle struct {
	Name          string
	PinnedAt      int64
	Status        string
	Paused        bool
	Queued        bool
	QueuedAt      int64
	QueueMode     string
	CompletedAt   int64
	FirstRunAt    int64
	DeadlineAt    int64
	SourceTaskIDs []int64
	CompanyIDs    []int64
	CategoryID    *int64
	CategoryName  string
}

// TaskLLMState captures the provider chain and its failover position.
type TaskLLMState struct {
	ProfileID      *int64
	ProfileIDs     []int64
	ActiveID       *int64
	ChainRevision  int64
	FailoverState  string
	FailoverReason string
}
