package task

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/norma/hook"
)

// Registry manages task membership, queries, live handles and state publication.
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

	BeginOperation(string) (release func(), ok bool)
	RunTask(string)

	// CommitCreation holds the company lock through insertion and publication
	// when the new task has company associations.
	CommitCreation(withCompanies bool, commit func() (dto.TaskInitialState, error)) (CreatedTask, error)

	// After BeginDelete succeeds, drain before commit. Abort on failure or
	// stop execution after commit. Archiving and deletion order Forget differently.
	BeginDelete(string) bool
	AbortDelete(string)
	DrainTask(ctx context.Context, id, busyMessage string) error
	StopExecution(string)

	// Validation runs under the admission lock against the current handle.
	CommitPause(id string, cause PauseCause, validate func(LifecycleState) error, commit func(int64) (string, error)) error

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
	// CommitCategoryChange publishes a rename or deletion (nil) only after commit succeeds.
	CommitCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error
	CommitCategoryAssignment(*int64, func() ([]string, string, error)) error
	CommitCompanyDeletion(int64, func() (int64, error)) (int64, error)

	// Live handles and membership.
	LookupExact(string) (Handle, bool)
	Resolve(string) Handle
	Ordered() []Handle
	OrderedIDs() []string
	LifecycleStatus(string) string
	LLMRecoveryTarget(string) (int64, LLMState, bool)
	NotifyActive()
	Forget(string, int64)
}

var _ Registry = (*taskRegistry)(nil)

// Engine provides live task state, agent operations and execution control
// for one application. All methods share the same task lifetime.
type Engine interface {
	// Runtime state.
	Ready() bool
	ReadyForTask(Handle) bool
	Started(string) bool
	IsPaused(string) bool
	IsDeleting(string) bool
	ActiveLLMCalls(string) int64
	LastActivity(string) int64

	// Agent operations.
	BeginTurn(context.Context) (context.Context, func(), bool)
	LookupExact(string) (Handle, bool)
	BeginLLMCall(string)
	EndLLMCall(string)
	EmitActivity(Handle, Activity) dto.Activity
	KillWork(intentID int64) error
	SteerWork(intentID int64, message string) error

	// Task execution.
	BeginOperation(string) (release func(), ok bool)
	Run(context.Context, Handle)
	StopTask(string)
	StartDeadline(context.Context, Handle)
	Settling(string) bool
	Pause(string, PauseCause)
	Resume(Handle)
	ControlWork(context.Context, int64, string) error
	RunDetachedIntent(context.Context, Handle, int64, string, string, string) error
	CancelWorkerSide(string, int64, int64)
	Touch(Handle)
}

// ArchiveSignal coalesces wakeups for one application's archive worker.
type ArchiveSignal interface {
	NotifyWorker()
	Wake() <-chan struct{}
}

// Scheduler handles component requests against exact task IDs.
type Scheduler interface {
	Admit(id, mode string) (queued bool, err error)
	// ResumePaused validates the current handle under the admission lock.
	ResumePaused(id string, validate func(LifecycleState) error) (queued bool, err error)
	// Reconcile requests an asynchronous pass, including from inside the admission lock.
	Reconcile()
}

// RuntimeScheduler adds operations reserved for startup and task execution.
type RuntimeScheduler interface {
	Scheduler
	Admission
	BeginDelete(string) bool
	AbortDelete(string)
	ReconcileNow()
	WorkerCount() int
	SetGoals(component.TaskGoals)
	Engine() Engine
}

// Handle identifies a live task and exposes detached values and synchronized
// state publication. Components read detached snapshots through Registry.
type Handle interface {
	TaskID() string
	// Info returns identity and creation-time configuration by value.
	Info() dto.TaskInfo
	// Snapshot returns detached values; handles never assemble API results.
	Snapshot() TaskSnapshot
	// LifecycleState returns the live pause/queue/terminal flags used by control.
	LifecycleState() LifecycleState
	SnapshotLifecycle() LifecycleSnapshot
	// updateLifecycle applies a change under the handle lock. The callback
	// must not perform I/O or re-enter the handle or registry.
	updateLifecycle(func(*LifecycleSnapshot))
	// TaskLLMState returns a detached provider-chain snapshot.
	TaskLLMState() LLMState
	// SetTaskLLMState publishes a committed chain; revision ordering is enforced
	// by the handle.
	SetTaskLLMState(LLMState)
	RemoveSource(int64)
	AuditSnapshot() (dto.TaskAudit, bool)
	Hooks() *hook.Registry
	Wakeups() <-chan struct{}
	DrainTriggers() []dto.TaskTriggerEvent
	NotifyDone(int64)
	NotifyFinding(int64, string)
	NotifyHint([]string)
	Notify()
	NotifyCancelled(int64, string, string)
	NotifyGoal([]string)
	NotifyGoalEdited(oldText, newText string)
	NotifyGoalDeleted(string)
	SetMetadata(dto.TaskMetadata)
	// UpdateCompanyIDs runs update under the handle's state lock. The callback
	// must not retain the input slice or re-enter the handle or registry.
	UpdateCompanyIDs(update func([]int64) []int64)
	// UpdateCategory runs update under the handle's state lock. The callback
	// must not retain the ID pointer or re-enter the handle or registry.
	UpdateCategory(update func(*int64, string) (*int64, string))
}

// Guard keeps execution hooks and their audit trail on the same task. The
// implementation owns the log and returns detached entries and counts.
type Guard interface {
	Hooks() *hook.Registry
	Audit() []dto.TaskAuditEntry
	Attributions() map[string]int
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

// Admission keeps creation and agent callbacks bound to the original instance.
type Admission interface {
	AdmitHandle(Handle, string) (queued bool, err error)
}

// ChatTurns keeps a cancelled turn busy until its final writes finish.
type ChatTurns interface {
	Busy(string) bool
	Cancel(string, error) bool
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

// Models provides the current retry policy and owns cached agents.
type Models interface {
	Ready() bool
	WorkerRetryRules() (intent, empty dto.RetryRule)
	EvictTask(string)
}

// Agents resolves the current task model chain on each turn.
type Agents interface {
	ResolveTaskAgents(Handle) (*agent.Planner, *agent.Worker)
	DecomposeGoals(context.Context, dto.TaskInfo) []dto.GoalInput
}
