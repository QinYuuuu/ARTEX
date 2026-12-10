package db

import "time"

// TaskStore owns task registry and related context persistence. It borrows the
// application's PostgreSQL connection; callers retain ownership of its lifecycle.
// Category, template, archive and asset stores remain separate responsibilities.
type TaskStore interface {
	ApplyTaskAdmission(id int64, status string, queued bool, mode string, preservePosition bool, expectedStatus string) (TaskAdmissionState, error)
	ApplyTaskPause(id int64) (string, error)
	EnqueueTask(id int64, mode string) (time.Time, string, error)
	CreateTask(description, goal string, llmProfileID *int64, timeoutSeconds, planHeartbeatSeconds int) (*Task, error)
	CreateTaskWithOptions(description, goal string, opts TaskCreateOptions) (*Task, error)
	SetParentRef(id int64, parentRef string) error
	ListTasks() ([]*Task, error)
	UpdateTask(id int64, patch TaskPatch) (*Task, error)
	GetTask(id int64) (*Task, error)
	SetPaused(id int64, paused bool) error
	Enqueue(id int64, mode string) error
	Dequeue(id int64, clearMode bool) error
	SetQueued(id int64, queued bool) error
	SetStatus(id int64, status string) error
	SetTerminalStatusGuarded(id int64, status string) (won bool, err error)
	StampFirstRun(id int64, timeoutSeconds int) (*time.Time, error)
	DeleteTask(id int64) error
	DeleteTaskCascade(id int64, deleteAssets, deleteFindings bool, deleteLLMRecords ...bool) (TaskDeleteResult, error)
	DeleteTaskCascadePrepared(
		id int64,
		deleteAssets, deleteFindings, deleteLLMRecords bool,
		prepare func(TaskDeletePreparation) error,
	) (TaskDeleteResult, error)
	TaskSourceIDs(taskID int64) ([]int64, error)
	TaskCompanyIDs(taskID int64) ([]int64, error)
	TaskSources(taskID int64) ([]TaskSource, error)
	TaskLLMProfiles(taskID int64) ([]TaskLLMProfile, error)
	ReplaceTaskLLMProfiles(taskID int64, profileIDs []int64, activeProfileID int64) error
	MarkTaskLLMProfileQuotaExhausted(taskID, profileID int64, reason string) (TaskLLMTransition, error)
	MarkTaskLLMProfileQuotaExhaustedAtRevision(taskID, profileID, revision int64, reason string) (TaskLLMTransition, error)
}

type taskStoreImpl struct {
	db *DB
}

var _ TaskStore = (*taskStoreImpl)(nil)

// NewTaskStore borrows the initialized shared connection.
func NewTaskStore() TaskStore { return NewTaskStoreWithDB(GetDB()) }

// NewTaskStoreWithDB borrows an independently owned connection without opening
// another pool or initializing schema.
func NewTaskStoreWithDB(db *DB) TaskStore { return &taskStoreImpl{db: db} }
