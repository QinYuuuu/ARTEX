package task

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// TaskRegistry exposes live task operations without granting components
// access to task handles or registry locks.
type TaskRegistry interface {
	BeginOperation(string) (release func(), ok bool)
	Admit(string, string) (queued bool, err error)
	RunTask(string)
	CreateTask(in dto.TaskCreate, parent string) (CreatedTask, error)
	DeleteTask(context.Context, string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)

	// Execution control keeps live lifecycle, engine state, the deletion
	// barrier and scheduling side effects with the runtime owner.
	PauseTask(string) (dto.TaskControlResult, error)
	ResumeTask(string) (dto.TaskControlResult, error)
	WorkerGate(string) error
	RunDetachedIntent(context.Context, string, int64, string, string, string) error
	ControlWork(context.Context, int64, string) error
	CancelWorkerSide(string, int64, int64)
	NotifyCancelled(string, int64, string, string)
	TaskLLMState(string) (LLMState, bool)
	CommitTaskLLMState(string, LLMState) bool
	EmitActivity(string, Activity) (dto.Activity, error)
	// Touch records activity on the live handle without persisting or
	// broadcasting. Follow-up work that commits its own audit row uses it after
	// publishing that exact row.
	Touch(string)
	Reconcile()

	// Exact task IDs only.
	Exists(string) bool
	TaskQueued(string) (queued, exists bool)
	ExplorationID(string) (int64, bool)
	GoalAdditionTarget(string) (explorationID int64, publish func(text string), ok bool)
	GoalEditTarget(string) (explorationID int64, publish func(oldText, newText string), ok bool)
	GoalDeletionTarget(string) (explorationID int64, notify func(string), ok bool)
	TaskSources(string) []int64
	WorkContext(string) (dto.TaskWorkContext, bool)

	ActiveID() string
	// These snapshots also accept "" and "active" for the selected task.
	ReportSource(string) (dto.TaskReportSource, bool)
	ResolveExplorationTask(string) (dto.ExplorationTask, bool)
	AuditSnapshot(string) (dto.TaskAudit, bool)

	Notify(string)
	SelectActive(string) bool
	CommitMetadata(string, func() (*dto.TaskMetadata, error)) (published bool, err error)
	CommitCategoryAssignment(*int64, func() ([]string, string, error)) error
}

var _ TaskRegistry = (*Registry)(nil)

// TaskReader provides detached runtime snapshots and live engine observations.
// Task response DTOs are assembled by component/tasks.
// Only ResolveTask accepts "" and "active" as aliases for the selected task.
type TaskReader interface {
	List() []TaskSnapshot
	Get(string) *TaskSnapshot
	LastActivity(string) int64
	IsDeleting(string) bool
	TaskStatus(string) (string, bool)
	Ready() bool
	ResolveTask(string) (Observation, bool)
}

var _ TaskReader = (*Queries)(nil)
