// Package tasks forwards task snapshots and metadata writes to their existing
// owner. It does not own task state, locks, or background work.
package tasks

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

// AuditTask keeps the audit reader bound to one resolved task. Snapshots and
// their locks remain owned by the existing guard.
type AuditTask interface {
	Audit() []dto.TaskAuditEntry
	Attributions() map[string]int
}

type Runtime interface {
	ActiveID() string
	SetActive(string) bool
	TaskQueued(string) (queued, exists bool)
	// RunTask uses the runtime owner's application context, not a request context.
	RunTask(string)
	ResolveReportTask(string) (dto.TaskReportSource, bool)
	ResolveAuditTask(string) (AuditTask, bool)
	List() []dto.Task
	Get(string) *dto.Task
	LastActivity(string) int64
	UpdateMetadata(string, dto.TaskMetadataPatch) (*dto.Task, error)
	ValidateProfiles([]int64) error
	TaskExists(string) bool
	CreateTask(context.Context, dto.TaskCreate) (dto.Task, error)
	DeleteTask(context.Context, string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)
	SetTaskCategory(context.Context, string, *int64) (*dto.TaskCategory, error)
	SetTasksCategory(context.Context, []string, *int64) (map[string]bool, *dto.TaskCategory, error)
	BeginOperation(string) (func(), bool)
	ControlTask(string, string) (dto.TaskControlResult, error)
	ControlIntent(context.Context, string, int64, string, string, string) (dto.IntentControlResult, error)
	RerunIntent(context.Context, string, int64) (dto.IntentRerunResult, error)
	RerunBlocked(context.Context, string) (dto.IntentRerunResult, error)
	SendWorkerMessage(context.Context, string, int64, string, string) (dto.WorkerMessageResult, error)
	TaskWork(string) (dto.TaskWorkContext, bool)
	NotifyTask(string)
	ListGoals(string) ([]dto.Goal, error)
	AddGoal(string, string, string) (dto.Goal, error)
	EditGoal(string, int64, string, string) (dto.Goal, error)
	DeleteGoal(string, int64) error
	ListConstraints(string) ([]dto.Constraint, error)
	AddConstraint(string, string, string) (dto.Constraint, error)
	EditConstraint(string, int64, string, string) (dto.Constraint, error)
	DeleteConstraint(string, int64) error
	ReplaceLLM(context.Context, string, []int64, int64) (dto.TaskLLMUpdateResult, error)
	ResolveLLM(string) (dto.TaskLLMRoles, error)
}

type Bindings struct {
	ActiveIDFunc          func() string
	SetActiveFunc         func(string) bool
	TaskQueuedFunc        func(string) (bool, bool)
	RunTaskFunc           func(string)
	ResolveReportTaskFunc func(string) (dto.TaskReportSource, bool)
	ResolveAuditTaskFunc  func(string) (AuditTask, bool)
	ListFunc              func() []dto.Task
	GetFunc               func(string) *dto.Task
	LastActivityFunc      func(string) int64
	UpdateMetadataFunc    func(string, dto.TaskMetadataPatch) (*dto.Task, error)
	ValidateProfilesFunc  func([]int64) error
	TaskExistsFunc        func(string) bool
	CreateTaskFunc        func(context.Context, dto.TaskCreate) (dto.Task, error)
	DeleteTaskFunc        func(context.Context, string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)
	SetTaskCategoryFunc   func(context.Context, string, *int64) (*dto.TaskCategory, error)
	SetTasksCategoryFunc  func(context.Context, []string, *int64) (map[string]bool, *dto.TaskCategory, error)
	BeginOperationFunc    func(string) (func(), bool)
	ControlTaskFunc       func(string, string) (dto.TaskControlResult, error)
	ControlIntentFunc     func(context.Context, string, int64, string, string, string) (dto.IntentControlResult, error)
	RerunIntentFunc       func(context.Context, string, int64) (dto.IntentRerunResult, error)
	RerunBlockedFunc      func(context.Context, string) (dto.IntentRerunResult, error)
	SendWorkerMessageFunc func(context.Context, string, int64, string, string) (dto.WorkerMessageResult, error)
	TaskWorkFunc          func(string) (dto.TaskWorkContext, bool)
	NotifyTaskFunc        func(string)
	ListGoalsFunc         func(string) ([]dto.Goal, error)
	AddGoalFunc           func(string, string, string) (dto.Goal, error)
	EditGoalFunc          func(string, int64, string, string) (dto.Goal, error)
	DeleteGoalFunc        func(string, int64) error
	ListConstraintsFunc   func(string) ([]dto.Constraint, error)
	AddConstraintFunc     func(string, string, string) (dto.Constraint, error)
	EditConstraintFunc    func(string, int64, string, string) (dto.Constraint, error)
	DeleteConstraintFunc  func(string, int64) error
	ReplaceLLMFunc        func(context.Context, string, []int64, int64) (dto.TaskLLMUpdateResult, error)
	ResolveLLMFunc        func(string) (dto.TaskLLMRoles, error)
}

func (b Bindings) ActiveID() string { return b.ActiveIDFunc() }

func (b Bindings) SetActive(id string) bool { return b.SetActiveFunc(id) }

func (b Bindings) TaskQueued(id string) (bool, bool) { return b.TaskQueuedFunc(id) }

func (b Bindings) RunTask(id string) { b.RunTaskFunc(id) }

func (b Bindings) ResolveReportTask(id string) (dto.TaskReportSource, bool) {
	return b.ResolveReportTaskFunc(id)
}

func (b Bindings) ResolveAuditTask(id string) (AuditTask, bool) {
	return b.ResolveAuditTaskFunc(id)
}

func (b Bindings) List() []dto.Task { return b.ListFunc() }

func (b Bindings) Get(id string) *dto.Task { return b.GetFunc(id) }

func (b Bindings) LastActivity(id string) int64 { return b.LastActivityFunc(id) }

func (b Bindings) UpdateMetadata(id string, patch dto.TaskMetadataPatch) (*dto.Task, error) {
	return b.UpdateMetadataFunc(id, patch)
}

func (b Bindings) ValidateProfiles(ids []int64) error { return b.ValidateProfilesFunc(ids) }

func (b Bindings) TaskExists(id string) bool { return b.TaskExistsFunc(id) }

func (b Bindings) CreateTask(ctx context.Context, in dto.TaskCreate) (dto.Task, error) {
	return b.CreateTaskFunc(ctx, in)
}

func (b Bindings) DeleteTask(ctx context.Context, id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	return b.DeleteTaskFunc(ctx, id, opts)
}

func (b Bindings) SetTaskCategory(ctx context.Context, id string, categoryID *int64) (*dto.TaskCategory, error) {
	return b.SetTaskCategoryFunc(ctx, id, categoryID)
}

func (b Bindings) SetTasksCategory(ctx context.Context, ids []string, categoryID *int64) (map[string]bool, *dto.TaskCategory, error) {
	return b.SetTasksCategoryFunc(ctx, ids, categoryID)
}

func (b Bindings) BeginOperation(id string) (func(), bool) { return b.BeginOperationFunc(id) }

func (b Bindings) ControlTask(id, action string) (dto.TaskControlResult, error) {
	return b.ControlTaskFunc(id, action)
}

func (b Bindings) ControlIntent(ctx context.Context, id string, iid int64, action, reason, mode string) (dto.IntentControlResult, error) {
	return b.ControlIntentFunc(ctx, id, iid, action, reason, mode)
}

func (b Bindings) RerunIntent(ctx context.Context, id string, iid int64) (dto.IntentRerunResult, error) {
	return b.RerunIntentFunc(ctx, id, iid)
}

func (b Bindings) RerunBlocked(ctx context.Context, id string) (dto.IntentRerunResult, error) {
	return b.RerunBlockedFunc(ctx, id)
}

func (b Bindings) SendWorkerMessage(ctx context.Context, id string, iid int64, message, requestID string) (dto.WorkerMessageResult, error) {
	return b.SendWorkerMessageFunc(ctx, id, iid, message, requestID)
}

func (b Bindings) TaskWork(id string) (dto.TaskWorkContext, bool) { return b.TaskWorkFunc(id) }

func (b Bindings) NotifyTask(id string) { b.NotifyTaskFunc(id) }

func (b Bindings) ListGoals(id string) ([]dto.Goal, error) { return b.ListGoalsFunc(id) }

func (b Bindings) AddGoal(id, text, vulnclass string) (dto.Goal, error) {
	return b.AddGoalFunc(id, text, vulnclass)
}

func (b Bindings) EditGoal(id string, gid int64, text, vulnclass string) (dto.Goal, error) {
	return b.EditGoalFunc(id, gid, text, vulnclass)
}

func (b Bindings) DeleteGoal(id string, gid int64) error { return b.DeleteGoalFunc(id, gid) }

func (b Bindings) ListConstraints(id string) ([]dto.Constraint, error) {
	return b.ListConstraintsFunc(id)
}

func (b Bindings) AddConstraint(id, kind, text string) (dto.Constraint, error) {
	return b.AddConstraintFunc(id, kind, text)
}

func (b Bindings) EditConstraint(id string, cid int64, kind, text string) (dto.Constraint, error) {
	return b.EditConstraintFunc(id, cid, kind, text)
}

func (b Bindings) DeleteConstraint(id string, cid int64) error {
	return b.DeleteConstraintFunc(id, cid)
}

func (b Bindings) ReplaceLLM(ctx context.Context, id string, ids []int64, active int64) (dto.TaskLLMUpdateResult, error) {
	return b.ReplaceLLMFunc(ctx, id, ids, active)
}

func (b Bindings) ResolveLLM(id string) (dto.TaskLLMRoles, error) {
	return b.ResolveLLMFunc(id)
}

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task runtime ID is required")
	}
	if b.ActiveIDFunc == nil || b.SetActiveFunc == nil || b.TaskQueuedFunc == nil || b.RunTaskFunc == nil ||
		b.ResolveReportTaskFunc == nil || b.ResolveAuditTaskFunc == nil ||
		b.ListFunc == nil || b.GetFunc == nil || b.LastActivityFunc == nil || b.UpdateMetadataFunc == nil ||
		b.ValidateProfilesFunc == nil || b.TaskExistsFunc == nil || b.CreateTaskFunc == nil || b.DeleteTaskFunc == nil ||
		b.SetTaskCategoryFunc == nil || b.SetTasksCategoryFunc == nil || b.BeginOperationFunc == nil ||
		b.ControlTaskFunc == nil || b.ControlIntentFunc == nil || b.RerunIntentFunc == nil ||
		b.RerunBlockedFunc == nil || b.SendWorkerMessageFunc == nil || b.TaskWorkFunc == nil || b.NotifyTaskFunc == nil ||
		b.ListGoalsFunc == nil || b.AddGoalFunc == nil || b.EditGoalFunc == nil || b.DeleteGoalFunc == nil ||
		b.ListConstraintsFunc == nil || b.AddConstraintFunc == nil || b.EditConstraintFunc == nil || b.DeleteConstraintFunc == nil ||
		b.ReplaceLLMFunc == nil || b.ResolveLLMFunc == nil {
		return nil, errors.New("task bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("task runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("task runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
