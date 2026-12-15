package task

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

// GoalDecomposer runs the task-bound model and streams its execution activity.
type GoalDecomposer func(context.Context, dto.TaskInfo) []dto.GoalInput

// Execution provides access to the existing execution and storage owners.
// The registry and engine are shared with queries for the same application.
type Execution struct {
	Context     context.Context
	Runner      Runner
	Tasks       db.TaskStore
	Interceptor component.InterceptPolicy
	Deletion    component.TaskDeletion
	Admission   Admission
	Engine      EngineControl
	Scheduler   Scheduler
	BeginDelete func(string) bool
	AbortDelete func(string)
	Drain       Drain
	EvictAgents func(string)
	Goals       GoalDecomposer
}

type Runner interface {
	BeginOperation(string) (release func(), ok bool)
	Run(context.Context, Handle)
	StopTask(string)
	RestoreTask(context.Context, int64)
}

var errExecutionUnavailable = apperrors.New(apperrors.Unavailable, "task execution is not initialized")

// BeginOperation shares the engine deletion barrier with task bootstrap.
// Callers check membership separately and must release each admitted operation.
func (r *Registry) BeginOperation(id string) (release func(), ok bool) {
	if r.execution == nil {
		return nil, false
	}
	return r.execution.Runner.BeginOperation(id)
}

// Admit schedules work for the exact live task. Callers hold an operation slot
// and recheck membership after any storage commit, so a removed task cannot be
// revived through a stale handle.
func (r *Registry) Admit(id, mode string) (queued bool, err error) {
	if r.execution == nil {
		return false, errExecutionUnavailable
	}
	task := r.exact(id)
	if task == nil {
		return false, errors.New("task not found")
	}
	return r.execution.Admission.Admit(task, mode)
}

func (r *Registry) RunTask(id string) {
	if r.execution == nil {
		return
	}
	if task := r.exact(id); task != nil {
		r.execution.Runner.Run(r.execution.Context, task)
	}
}

// CreatedTask keeps admission and the response snapshot bound to the original
// instance even if the task is archived and restored under the same ID.
type CreatedTask interface {
	Info() dto.TaskInfo
	BeginOperation() (release func(), ok bool)
	Admit(mode string) (queued bool, err error)
	Snapshot() TaskSnapshot
}

type createdTask struct {
	registry *Registry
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
	return Snapshot(c.task, c.registry.engine)
}

// CreateTask commits and publishes the handle and active selection together.
// Release the company lock before the caller prepares or schedules the task.
func (r *Registry) CreateTask(in dto.TaskCreate, parent string) (CreatedTask, error) {
	if r.execution == nil {
		return nil, errExecutionUnavailable
	}
	if len(in.CompanyIDs) > 0 {
		defer r.LockCompanyChange()()
	}
	row, err := r.execution.Tasks.CreateTaskWithOptions(in.Description, in.Goal, createOptions(in))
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

// Admission uses the same scheduler for new tasks and follow-up work.
type Admission struct {
	Admit func(task Handle, mode string) (queued bool, err error)
	// ResumePaused runs the paused-task admission path. It rechecks the paused
	// precondition under the scheduler lock before committing.
	ResumePaused func(Handle) (queued bool, err error)
}

// Revive is best effort because the goal write has already committed.
func (a Admission) Revive(task Handle) {
	if _, err := a.Admit(task, "resume"); err != nil {
		log.Printf("[revive] task %s 恢复失败: %v", task.TaskID(), err)
	}
}

// Drain gives execution, chat and side questions one shared time budget.
type Drain struct {
	CancelChat    func(string)
	PauseChat     func(string)
	WaitIdle      func(context.Context, string) error
	SideQuestions func(context.Context, string) error
}

func (d Drain) Wait(ctx context.Context, id, busyMessage string) error {
	d.CancelChat(id)
	drainCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := d.WaitIdle(drainCtx, id); err != nil {
		return errors.New(busyMessage)
	}
	return d.SideQuestions(drainCtx, id)
}

func (r *Registry) DeleteTask(ctx context.Context, id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	exec := r.execution
	if exec == nil {
		return dto.TaskDeleteResult{}, errExecutionUnavailable
	}
	if !exec.BeginDelete(id) {
		return dto.TaskDeleteResult{}, apperrors.New(apperrors.Conflict, "任务正在删除")
	}
	committed := false
	defer func() {
		if !committed {
			exec.AbortDelete(id)
		}
	}()

	if err := exec.Drain.Wait(ctx, id, "任务仍有运行中的 Agent，删除已取消"); err != nil {
		return dto.TaskDeleteResult{}, apperrors.New(apperrors.Conflict, err.Error())
	}
	result, err := exec.Deletion.Delete(id, opts)
	if err != nil {
		var cleanup *apperrors.TaskDeleteCommittedError
		if !errors.As(err, &cleanup) {
			return dto.TaskDeleteResult{}, err
		}
		result.CleanupWarning = err.Error()
	}
	// A failed final purge cannot undo the database commit. Do not reopen
	// execution even if the subsequent teardown fails.
	committed = true
	numericID, _ := strconv.ParseInt(id, 10, 64)
	r.Forget(id, numericID)
	exec.Runner.StopTask(id)
	exec.EvictAgents(id)
	return result, nil
}

// Forget atomically removes a task, its source references and its selection.
// Archiving and deletion share this publication step.
func (r *Registry) Forget(id string, numericID int64) {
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
