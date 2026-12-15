package task

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/hook"
)

// Registry manages task membership, live handles and state publication.
// Use TaskReader for detached task snapshots.
type Registry interface {
	BeginOperation(string) (release func(), ok bool)
	Admit(string, string) (queued bool, err error)
	RunTask(string)

	// CommitCreation holds the company lock through insertion and publication
	// when the new task has company associations.
	CommitCreation(parent string, withCompanies bool, commit func() (*db.Task, error)) (CreatedTask, error)

	// After BeginDelete succeeds, drain before commit. Abort on failure or
	// stop execution after commit. Archiving and deletion order Forget differently.
	BeginDelete(string) bool
	AbortDelete(string)
	DrainTask(ctx context.Context, id, busyMessage string) error
	StopExecution(string)

	// Validation runs under the admission lock against the current handle.
	CommitPause(id string, cause PauseCause, validate func(LifecycleState) error, commit func(int64) (string, error)) error
	ResumePaused(id string, validate func(LifecycleState) error) (queued bool, err error)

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
	// CommitCategoryChange publishes a rename or deletion (nil) only after commit succeeds.
	CommitCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error
	CommitCategoryAssignment(*int64, func() ([]string, string, error)) error
	CommitCompanyDeletion(int64, func() (int64, error)) (int64, error)

	// Live handles and scheduling.
	LookupExact(string) (Handle, bool)
	Resolve(string) Handle
	Ordered() []Handle
	OrderedIDs() []string
	LifecycleStatus(string) string
	LLMRecoveryTarget(string) (int64, LLMState, bool)
	NotifyActive()
	Forget(string, int64)
	PromotionCandidates() []Handle
	Read(func(View))
	Write(func(Writer))

	// The callbacks run synchronously under the registry's shared locks.
	// Acquire admission before state changes, then membership via Read or Write.
	WithAdmission(func())
	WithStateChange(func() error) error
}

var _ Registry = (*taskRegistry)(nil)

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

var _ TaskReader = (*queries)(nil)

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

// View is valid only during Read or Write. A read view cannot mutate membership.
type View interface {
	Get(string) Handle
	ActiveID() string
	Active() Handle
	List() []Handle
}

// Writer publishes changes atomically during Write. Do not re-enter the registry.
type Writer interface {
	View
	Put(Handle)
	Delete(string)
	SetActive(string) bool
}

// ArchiveSignal coalesces wakeups for one application's archive worker.
type ArchiveSignal interface {
	NotifyWorker()
	Wake() <-chan struct{}
}

// Scheduler exposes the application's admission and startup operations.
type Scheduler interface {
	Admission
	Reconcile()
	WorkerCount() int
	SetGoals(component.TaskGoals)
	Engine() Engine
}

// Handle identifies a live task and exposes detached values and synchronized
// state publication. Components read detached snapshots through TaskReader.
type Handle interface {
	TaskID() string
	// Info returns identity and creation-time configuration by value.
	Info() dto.TaskInfo
	// Snapshot returns detached values; handles never assemble API results.
	Snapshot() TaskSnapshot
	// LifecycleState returns the live pause/queue/terminal flags used by control.
	LifecycleState() LifecycleState
	SnapshotLifecycle() LifecycleSnapshot
	// Lifecycle returns the complete mutable lifecycle under the handle's lock.
	Lifecycle() Lifecycle
	// ApplyLifecycle publishes a committed lifecycle transition. The handle keeps
	// its own lock; inherited-scope fields are left untouched.
	ApplyLifecycle(Lifecycle)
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

// Admission serializes all ways to start a task with deletion and archiving.
type Admission interface {
	Admit(Handle, string) (queued bool, err error)
	ResumePaused(Handle, func(LifecycleState) error) (queued bool, err error)
	BeginDelete(string) bool
	AbortDelete(string)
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
