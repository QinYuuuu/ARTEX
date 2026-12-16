package task

import (
	"context"
	"errors"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
)

// Only detached values cross the task runtime boundary.
type TaskSnapshot = dto.TaskSnapshot
type LifecycleState = dto.TaskLifecycleState
type LifecycleSnapshot = dto.TaskLifecycle
type LLMState = dto.TaskLLMState

// Registry exposes task queries and committed changes without giving callers
// access to the live handles or the membership index.
type Registry interface {
	// Detached snapshots and live engine observations. Among these queries,
	// only ResolveTask accepts "" and "active" for the selected task.
	List() []TaskSnapshot
	Get(string) *TaskSnapshot
	LastActivity(string) int64
	IsDeleting(string) bool
	TaskStatus(string) (string, bool)
	Ready() bool
	ResolveTask(string) (Observation, bool)

	// CommitCreation holds the company lock through insertion and publication
	// when the new task has company associations.
	CommitCreation(in dto.TaskCreation) (CreatedTask, error)

	TaskLLMState(string) (LLMState, bool)
	CommitTaskLLMState(string, LLMState) bool
	RestoreAfterLLMProfileDelete()
	// Exact task IDs only.
	Exists(string) bool
	TaskQueued(string) (queued, exists bool)
	ExplorationID(string) (int64, bool)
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
	// CommitCategoryChange publishes a rename or deletion (nil) only after commit succeeds.
	CommitCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error
	CommitCategoryAssignment(*int64, func() ([]string, string, error)) error
	CommitCompanyDeletion(int64, func() (int64, error)) (int64, error)

	NotifyActive()
	Forget(string, int64)
}

var _ Registry = (*taskRegistry)(nil)

// Engine provides live task state, agent operations and execution control
// for one application. All methods share the same task lifetime.
type Engine interface {
	// Chat shares the engine's deletion barrier and application lifetime.
	Chat() Chat

	// Task operations share the deletion barrier. Callers release each
	// admitted operation after completing their writes and notifications.
	BeginOperation(string) (release func(), ok bool)
	RunTask(string)
	DrainTask(ctx context.Context, id, busyMessage string) error
	StopTask(string)
	WorkerGate(string) error
	ControlWork(context.Context, int64, string) error
	RunDetachedIntent(context.Context, string, int64, string, string, string) error
	NotifyCancelled(string, int64, string, string)

	// Component calls use exact task IDs.
	EmitTaskActivity(string, Activity) (dto.ActivityEvent, error)
	// Touch updates the clock without writing or broadcasting another audit row.
	Touch(string)
}

// ArchiveSignal coalesces wakeups for one application's archive worker.
type ArchiveSignal interface {
	NotifyWorker()
	Wake() <-chan struct{}
}

// Control conflicts reflect the lifecycle observed under the admission lock.
var (
	ErrTaskTerminal      = errors.New("task is terminal")
	ErrTaskAlreadyPaused = errors.New("task is already paused")
	ErrTaskNotPaused     = errors.New("task is not paused")
)

// Scheduler coordinates task admission, deletion barriers and queue reconciliation.
type Scheduler interface {
	// Admit requires an exact task ID.
	Admit(id, mode string) (queued bool, err error)
	// Pause and resume validate the current handle under the admission lock.
	CommitPause(id string, cause PauseCause) error
	ResumePaused(id string) (queued bool, err error)
	BeginDelete(string) bool
	AbortDelete(string)

	// Capture the original task before a goal write. Publish only after commit.
	GoalAdditionTarget(string) (explorationID int64, publish func(text string), ok bool)
	GoalEditTarget(string) (explorationID int64, publish func(oldText, newText string), ok bool)
	GoalDeletionTarget(string) (explorationID int64, notify func(string), ok bool)

	// Reconcile requests an asynchronous pass, including from inside the admission lock.
	Reconcile()
	// ReconcileNow runs a synchronous pass for startup and periodic jobs.
	ReconcileNow()
	WorkerCount() int
	Engine() Engine
}

// CreatedTask keeps admission and the response snapshot bound to the original
// instance even if the task is archived and restored under the same ID.
type CreatedTask interface {
	Info() dto.TaskInfo
	BeginOperation() (release func(), ok bool)
	Admit(mode string) (queued bool, err error)
	Snapshot() TaskSnapshot
}

// Observation stays bound to the same task while statistics are being read.
type Observation interface {
	TaskID() string
	Info() dto.TaskInfo
	Ready() bool
	State() EngineState
}

// Chat owns main-agent turn admission, cancellation and attachment operations.
type Chat interface {
	// BeginTurn returns after launching the model turn or completing the
	// synchronous rule reply. The runtime owns both paths through cleanup.
	BeginTurn(id string, submission dto.ChatSubmission) (dto.ChatResult, error)
	Busy(id string) bool
	Cancel(id string, cause error) bool
	BeginUpload(id string) (token string, ok bool)
	FinishUpload(token string)
}

// ArchiveLifecycle uses the same admission barrier as deletion. Only workers
// need execution resources. Queue readers can continue to use LookupArchives.
type ArchiveLifecycle interface {
	BeginArchive(string) bool
	AbortArchive(string)
	DrainArchive(context.Context, string) error
	ForgetArchived(string, int64)
	LoadRestoredTask(int64)
}

// Models supplies shared providers and configuration without owning task state.
type Models interface {
	Ready() bool
	ProfileAvailable(int64) bool
	AgentBindingProvider(string) (llm.Provider, dto.ModelConfig, bool)
	AgentRevision() uint64
	GlobalProvider() (llm.Provider, dto.ModelConfig, bool)
	ProviderForProfile(int64) (llm.Provider, dto.ModelConfig, bool)
	LoadProfileConfig(int64) (dto.ModelConfig, bool)
}
