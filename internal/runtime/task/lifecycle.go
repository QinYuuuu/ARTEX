package task

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// Execution provides access to the existing execution and storage owners.
// The registry and engine are shared with queries for the same application.
type Execution struct {
	Context     context.Context
	Runner      Runner
	Storage     Storage
	Admission   Admission
	Engine      EngineControl
	Scheduler   Scheduler
	BeginDelete func(string) bool
	AbortDelete func(string)
	Drain       Drain
	EvictAgents func(string)
}

// Storage commits durable changes only. The caller publishes them to live tasks.
type Storage interface {
	Insert(dto.TaskCreate) (Handle, error)
	Delete(string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)
	// ApplyPause persists the user pause and publishes the committed lifecycle.
	ApplyPause(string) error
}

type Runner interface {
	BeginOperation(string) (release func(), ok bool)
	RunHandle(context.Context, Handle)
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
		r.execution.Runner.RunHandle(r.execution.Context, task)
	}
}

// CommitCreation serializes company association with company deletion. Publish
// the committed handle and selection together, then unlock before launching it.
func (r *Registry) CommitCreation(withCompanies bool, insert func() (Handle, error)) (Handle, error) {
	if withCompanies {
		defer r.LockCompanyChange()()
	}
	task, err := insert()
	if err != nil {
		return nil, err
	}
	r.Write(func(w Writer) {
		w.Put(task)
		w.SetActive(task.TaskID())
	})
	return task, nil
}

func (r *Registry) CreateTask(in dto.TaskCreate) (dto.Task, error) {
	if r.execution == nil {
		return dto.Task{}, errExecutionUnavailable
	}
	task, err := r.CommitCreation(len(in.CompanyIDs) > 0, func() (Handle, error) {
		return r.execution.Storage.Insert(in)
	})
	if err != nil {
		return dto.Task{}, err
	}
	log.Printf("[task] 新建任务 #%s «%s» 目标: %s", task.TaskID(), in.Description, in.Goal)
	r.execution.Admission.Launch(r.execution.Runner, task, in.Description+" "+in.Goal, in.SeedFirstIntent != nil && *in.SeedFirstIntent)
	return Snapshot(task, r.engine), nil
}

// Admission uses the same scheduler for new tasks and follow-up work. Preparation
// counts as in-flight work, but admission must run after releasing that slot.
type Admission struct {
	Prepare func(Handle, string, bool)
	Admit   func(task Handle, mode string) (queued bool, err error)
	// ResumePaused runs the paused-task admission path. It rechecks the paused
	// precondition under the scheduler lock before committing.
	ResumePaused func(Handle) (queued bool, err error)
}

func (a Admission) Launch(runner Runner, task Handle, text string, first bool) {
	release, ok := runner.BeginOperation(task.TaskID())
	if !ok {
		return
	}
	func() {
		defer release()
		a.Prepare(task, text, first)
	}()
	if _, err := a.Admit(task, "bootstrap"); err != nil {
		log.Printf("[concurrency] task %s 启动失败: %v", task.TaskID(), err)
	}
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
	result, err := exec.Storage.Delete(id, opts)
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
