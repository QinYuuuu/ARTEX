package task

import (
	"context"
	"errors"
	"log"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

// GoalDecomposer runs the task-bound model and streams its execution activity.
type GoalDecomposer func(context.Context, dto.TaskInfo) []dto.GoalInput

// execution provides access to the existing execution and storage owners.
// The registry and engine are shared with queries for the same application.
type execution struct {
	Context     context.Context
	Tasks       db.TaskStore
	Interceptor component.Intercept
	Admission   Admission
	Engine      Engine
	// RequestReconcile schedules a pass asynchronously, including under the admission lock.
	RequestReconcile func()
	Drain            drain
	EvictAgents      func(string)
	Goals            GoalDecomposer
}

var errExecutionUnavailable = apperrors.New(apperrors.Unavailable, "task execution is not initialized")

// BeginOperation shares the engine deletion barrier with task bootstrap.
// Callers check membership separately and must release each admitted operation.
func (r *taskRegistry) BeginOperation(id string) (release func(), ok bool) {
	if r.execution == nil {
		return nil, false
	}
	return r.execution.Engine.BeginOperation(id)
}

// Admit schedules work for the exact live task. Callers hold an operation slot
// and recheck membership after any storage commit, so a removed task cannot be
// revived through a stale handle.
func (r *taskRegistry) Admit(id, mode string) (queued bool, err error) {
	if r.execution == nil {
		return false, errExecutionUnavailable
	}
	task := r.exact(id)
	if task == nil {
		return false, errors.New("task not found")
	}
	return r.execution.Admission.Admit(task, mode)
}

func (r *taskRegistry) RunTask(id string) {
	if r.execution == nil {
		return
	}
	if task := r.exact(id); task != nil {
		r.execution.Engine.Run(r.execution.Context, task)
	}
}

type createdTask struct {
	registry *taskRegistry
	task     Handle
}

func (c createdTask) Info() dto.TaskInfo { return c.task.Info() }

func (c createdTask) BeginOperation() (func(), bool) {
	id := c.task.TaskID()
	release, ok := c.registry.BeginOperation(id)
	if !ok {
		return nil, false
	}
	if c.registry.exact(id) != c.task {
		release()
		return nil, false
	}
	return release, true
}

func (c createdTask) Admit(mode string) (bool, error) {
	return c.registry.execution.Admission.Admit(c.task, mode)
}

func (c createdTask) Snapshot() TaskSnapshot {
	return snapshot(c.task, c.registry.execution.Engine)
}

// CommitCreation publishes the committed handle and active selection together.
func (r *taskRegistry) CommitCreation(parent string, withCompanies bool, commit func() (*db.Task, error)) (CreatedTask, error) {
	if r.execution == nil {
		return nil, errExecutionUnavailable
	}
	if withCompanies {
		defer r.lockCompanyChange()()
	}
	row, err := commit()
	if err != nil {
		return nil, err
	}
	task := handleFromRecord(row, parent, r.execution.Interceptor)
	r.Write(func(w Writer) {
		w.Put(task)
		w.SetActive(task.TaskID())
	})
	return createdTask{registry: r, task: task}, nil
}

// Revive is best effort because the goal write has already committed.
func Revive(a Admission, task Handle) {
	if task == nil {
		return
	}
	if _, err := a.Admit(task, "resume"); err != nil {
		log.Printf("[revive] task %s 恢复失败: %v", task.TaskID(), err)
	}
}

// Removal and archiving use the same barrier and drain budget.
func (r *taskRegistry) BeginDelete(id string) bool {
	return r.execution != nil && r.execution.Admission.BeginDelete(id)
}

func (r *taskRegistry) AbortDelete(id string) {
	if r.execution != nil {
		r.execution.Admission.AbortDelete(id)
	}
}

func (r *taskRegistry) DrainTask(ctx context.Context, id, busyMessage string) error {
	if r.execution == nil {
		return errExecutionUnavailable
	}
	return r.execution.Drain.Wait(ctx, id, busyMessage)
}

// StopExecution joins task loops before evicting cached agents.
func (r *taskRegistry) StopExecution(id string) {
	if r.execution == nil {
		return
	}
	r.execution.Engine.StopTask(id)
	r.execution.EvictAgents(id)
}

// Forget atomically removes a task, its source references and its selection.
// Archiving and deletion share this publication step.
func (r *taskRegistry) Forget(id string, numericID int64) {
	r.Write(func(w Writer) {
		w.Delete(id)
		remaining := w.List()
		for _, task := range remaining {
			task.RemoveSource(numericID)
		}
		if w.ActiveID() == id {
			w.SetActive("")
			if len(remaining) > 0 {
				w.SetActive(remaining[0].TaskID())
			}
		}
	})
}
