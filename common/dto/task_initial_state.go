package dto

import "time"

// TaskCreation carries validated inputs. ParentRef is published with the handle
// before the separate best-effort reference write.
type TaskCreation struct {
	Description     string
	Goal            string
	ParentRef       string
	Spawned         bool // A tool request may omit ParentRef.
	SeedFirstIntent bool
	Options         TaskCreateOptions
}

// TaskCreateOptions contains the task data that must be committed atomically
// with the task/exploration row.
type TaskCreateOptions struct {
	Name                 string
	CategoryID           *int64
	SourceTaskIDs        []int64
	CompanyIDs           []int64
	LLMProfileIDs        []int64
	TimeoutSeconds       int
	PlanHeartbeatSeconds int
	// Omitted coverage defaults to enabled for legacy callers.
	CoverageEnabled *bool
	InterceptRules  []TaskAssetInterceptRuleInput
}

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

// TaskUnixSeconds encodes an optional lifecycle timestamp. An unset time is zero.
func TaskUnixSeconds(t *time.Time) int64 {
	if t == nil || t.IsZero() {
		return 0
	}
	return t.Unix()
}

// TaskQueueUnixNano preserves FIFO order for tasks queued within the same second.
func TaskQueueUnixNano(t *time.Time) int64 {
	if t == nil || t.IsZero() {
		return 0
	}
	return t.UnixNano()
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

// TaskLifecycleState contains the control flags from a single lifecycle read.
type TaskLifecycleState struct {
	Status   string
	Paused   bool
	Queued   bool
	Terminal bool
}

// TaskSnapshot is a detached read of one task. The runtime resolves Status
// for queries. Lifecycle timestamps use the same units as TaskInitialState.
type TaskSnapshot struct {
	Info      TaskInfo
	Lifecycle TaskLifecycle
	LLM       TaskLLMState
	Status    string
}
