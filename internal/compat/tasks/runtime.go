// Package tasks forwards execution operations to their existing
// owner. It does not own task state, locks, or background work.
package tasks

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	BeginOperation(string) (func(), bool)
	ControlTask(string, string) (dto.TaskControlResult, error)
	ControlIntent(context.Context, string, int64, string, string, string) (dto.IntentControlResult, error)
	RerunIntent(context.Context, string, int64) (dto.IntentRerunResult, error)
	RerunBlocked(context.Context, string) (dto.IntentRerunResult, error)
	SendWorkerMessage(context.Context, string, int64, string, string) (dto.WorkerMessageResult, error)
	ListGoals(string) ([]dto.Goal, error)
	AddGoal(string, string, string) (dto.Goal, error)
	EditGoal(string, int64, string, string) (dto.Goal, error)
	DeleteGoal(string, int64) error
	ReplaceLLM(context.Context, string, []int64, int64) (dto.TaskLLMUpdateResult, error)
	ResolveLLM(string) (dto.TaskLLMRoles, error)
}

type Bindings struct {
	BeginOperationFunc    func(string) (func(), bool)
	ControlTaskFunc       func(string, string) (dto.TaskControlResult, error)
	ControlIntentFunc     func(context.Context, string, int64, string, string, string) (dto.IntentControlResult, error)
	RerunIntentFunc       func(context.Context, string, int64) (dto.IntentRerunResult, error)
	RerunBlockedFunc      func(context.Context, string) (dto.IntentRerunResult, error)
	SendWorkerMessageFunc func(context.Context, string, int64, string, string) (dto.WorkerMessageResult, error)
	ListGoalsFunc         func(string) ([]dto.Goal, error)
	AddGoalFunc           func(string, string, string) (dto.Goal, error)
	EditGoalFunc          func(string, int64, string, string) (dto.Goal, error)
	DeleteGoalFunc        func(string, int64) error
	ReplaceLLMFunc        func(context.Context, string, []int64, int64) (dto.TaskLLMUpdateResult, error)
	ResolveLLMFunc        func(string) (dto.TaskLLMRoles, error)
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

func (b Bindings) ListGoals(id string) ([]dto.Goal, error) { return b.ListGoalsFunc(id) }

func (b Bindings) AddGoal(id, text, vulnclass string) (dto.Goal, error) {
	return b.AddGoalFunc(id, text, vulnclass)
}

func (b Bindings) EditGoal(id string, gid int64, text, vulnclass string) (dto.Goal, error) {
	return b.EditGoalFunc(id, gid, text, vulnclass)
}

func (b Bindings) DeleteGoal(id string, gid int64) error { return b.DeleteGoalFunc(id, gid) }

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
	if b.BeginOperationFunc == nil ||
		b.ControlTaskFunc == nil || b.ControlIntentFunc == nil || b.RerunIntentFunc == nil ||
		b.RerunBlockedFunc == nil || b.SendWorkerMessageFunc == nil ||
		b.ListGoalsFunc == nil || b.AddGoalFunc == nil || b.EditGoalFunc == nil || b.DeleteGoalFunc == nil ||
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
