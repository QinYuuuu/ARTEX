package task

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/runtime/guard"
)

// BeginOperation shares the engine deletion barrier with task bootstrap.
// Callers check membership separately and must release each admitted operation.
func (r *taskRegistry) BeginOperation(id string) (release func(), ok bool) {
	if r.execution == nil {
		return nil, false
	}
	return r.execution.Engine.BeginOperation(id)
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
	return c.registry.execution.Scheduler.AdmitHandle(c.task, mode)
}

func (c createdTask) Snapshot() TaskSnapshot {
	return snapshot(c.task, c.registry.execution.Engine)
}

// CommitCreation publishes the committed handle and active selection together.
func (r *taskRegistry) CommitCreation(withCompanies bool, commit func() (dto.TaskInitialState, error)) (CreatedTask, error) {
	if r.execution == nil {
		return nil, errExecutionUnavailable
	}
	if withCompanies {
		defer r.lockCompanyChange()()
	}
	initial, err := commit()
	if err != nil {
		return nil, err
	}
	task := r.newHandle(initial)
	r.write(func(w registryWriter) {
		w.Put(task)
		w.SetActive(task.TaskID())
	})
	return createdTask{registry: r, task: task}, nil
}

// Each incarnation has its own guard, including tasks restored under an old ID.
func (r *taskRegistry) newHandle(initial dto.TaskInitialState) Handle {
	return NewHandle(initial.Info, initial.Lifecycle, initial.LLM, guard.NewWithInterceptor(r.execution.Interceptor))
}

// Read outside the membership lock. Publish only missing tasks so archive
// restoration never replaces a live handle or its pending work.
func (r *taskRegistry) loadExisting() []Handle {
	states, err := r.execution.Recovery.ListTasks()
	if err != nil {
		log.Printf("[task] reload: %v", err)
		return nil
	}
	var loaded []Handle
	r.write(func(tasks registryWriter) {
		for _, initial := range states {
			if tasks.Get(initial.Info.ID) != nil {
				continue
			}
			t := r.newHandle(initial)
			tasks.Put(t)
			loaded = append(loaded, t)
		}
		if tasks.ActiveID() == "" {
			var newest Handle
			for _, t := range tasks.List() {
				if newest == nil || t.Info().CreatedAt > newest.Info().CreatedAt {
					newest = t
				}
			}
			if newest != nil {
				tasks.SetActive(newest.TaskID())
			}
		}
	})
	if len(loaded) > 0 {
		log.Printf("[task] reloaded %d task(s) from PG", len(loaded))
	}
	return loaded
}

// RestoreOnStartup uses the bound application context, including its side
// question publisher. Initial FIFO reconciliation runs after this returns.
func RestoreOnStartup(cfg *config.Config) error {
	b, err := lookupBinding(cfg)
	if err != nil {
		return err
	}
	r := b.registry
	if r.execution == nil {
		return errExecutionUnavailable
	}
	r.restoreOnStartup()
	return nil
}

func (r *taskRegistry) restoreOnStartup() {
	exec := r.execution
	// A previous process may have stopped with claimed intents. Only newly
	// loaded tasks need recovery. Existing handles may still have live owners.
	for _, t := range r.loadExisting() {
		state := t.LifecycleState()
		if n, _ := exec.Intents.ResetRunningIntents(t.Info().ExplorationID); n > 0 {
			log.Printf("[engine] task %s 重置 %d 个残留 running 意图为 open", t.TaskID(), n)
		}
		exec.restoreState(t, state)
	}
	// Start every admitted task, including idle paused loops, after restoring
	// all barriers. The active UI selection does not determine execution.
	for _, t := range r.Ordered() {
		state := t.LifecycleState()
		if !state.Queued && !state.Terminal {
			exec.Engine.Run(exec.Context, t)
		}
	}
}

// Absolute deadlines remain active during pauses and while waiting in FIFO.
func (e *execution) restoreState(t Handle, state LifecycleState) {
	if state.Paused {
		e.Engine.Pause(t.TaskID(), PauseOnReload)
	}
	if !state.Terminal {
		e.Engine.StartDeadline(e.Context, t)
	}
}

// CommitPause keeps validation, the temporary execution barrier and publication
// under one admission lock. A failed write undoes only a newly installed pause.
func (r *taskRegistry) CommitPause(id string, cause PauseCause, validate func(LifecycleState) error, commit func(int64) (string, error)) error {
	exec := r.execution
	if exec == nil || exec.Engine == nil || exec.Scheduler == nil ||
		validate == nil || commit == nil || exec.Drain.Chat == nil {
		return errExecutionUnavailable
	}
	if r.exact(id) == nil {
		return errors.New("task not found")
	}
	defer r.lockAdmission()()
	current := r.exact(id)
	if current == nil || exec.Engine.IsDeleting(id) {
		return errors.New("任务正在删除，无法控制")
	}
	release, ok := exec.Engine.BeginOperation(id)
	if !ok {
		return errors.New("任务正在删除，无法控制")
	}
	defer release()
	state := current.LifecycleState()
	if err := validate(state); err != nil {
		return err
	}
	wasEnginePaused := exec.Engine.IsPaused(id)
	exec.Engine.Pause(id, cause)
	if err := applyPause(r, commit, id); err != nil {
		if !wasEnginePaused && !state.Queued {
			exec.Engine.Resume(current)
		}
		return err
	}
	// The main agent is independently cancellable. Only cancel its current
	// turn after the persistent pause commits, so a failed control request is
	// fully compensated and does not lose an otherwise valid turn.
	exec.Drain.Chat.Cancel(id, apperrors.AbortChatPausedWithTask)
	exec.Scheduler.Reconcile()
	return nil
}

// WorkerGate applies the lifecycle gates that precede a worker message. It
// returns conflict errors directly so the component keeps their HTTP meaning.
func (r *taskRegistry) WorkerGate(id string) error {
	exec := r.execution
	if exec == nil || exec.Engine == nil {
		return errExecutionUnavailable
	}
	task := r.exact(id)
	if task == nil {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	if exec.Engine.IsDeleting(id) {
		return apperrors.New(apperrors.Conflict, "任务正在删除，无法向 Worker 发送消息")
	}
	state := task.LifecycleState()
	switch {
	case state.Paused || exec.Engine.IsPaused(id):
		return apperrors.New(apperrors.Conflict, "任务已暂停，请先恢复任务再向 Worker 发送消息")
	case state.Queued:
		return apperrors.New(apperrors.Conflict, "排队中的任务无法向 Worker 发送消息")
	case state.Terminal:
		return apperrors.New(apperrors.Conflict, "终态任务无法向 Worker 发送消息")
	case exec.Engine.Settling(id):
		return apperrors.New(apperrors.Conflict, "任务正在收尾，无法向 Worker 发送消息")
	}
	return nil
}

// RunDetachedIntent starts one paused worker on a detached run.
func (r *taskRegistry) RunDetachedIntent(ctx context.Context, id string, iid int64, requestID, message, agentMessage string) error {
	exec := r.execution
	if exec == nil || exec.Engine == nil {
		return errExecutionUnavailable
	}
	task := r.exact(id)
	if task == nil {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	return exec.Engine.RunDetachedIntent(ctx, task, iid, requestID, message, agentMessage)
}

// ControlWork forwards pause/cancel to the engine's in-flight work registry.
func (r *taskRegistry) ControlWork(ctx context.Context, intentID int64, action string) error {
	exec := r.execution
	if exec == nil || exec.Engine == nil {
		return errExecutionUnavailable
	}
	return exec.Engine.ControlWork(ctx, intentID, action)
}

// CancelWorkerSide stops side questions attached to one worker intent.
func (r *taskRegistry) CancelWorkerSide(id string, expID, iid int64) {
	if r.execution == nil || r.execution.Engine == nil {
		return
	}
	r.execution.Engine.CancelWorkerSide(id, expID, iid)
}

// NotifyCancelled wakes the task planner with one cancelled-intent trigger.
func (r *taskRegistry) NotifyCancelled(id string, iid int64, summary, reason string) {
	task := r.exact(id)
	if task == nil {
		return
	}
	task.NotifyCancelled(iid, summary, reason)
}

// GoalAdditionTarget captures the task before the write. Publish a single
// goal event before resuming the task, even if the active selection changed.
func (r *taskRegistry) GoalAdditionTarget(id string) (explorationID int64, publish func(text string), ok bool) {
	task := r.exact(id)
	if task == nil || r.execution == nil {
		return 0, nil, false
	}
	scheduler := r.execution.Scheduler
	return task.Info().ExplorationID, func(text string) {
		task.NotifyGoal([]string{text})
		revive(scheduler.AdmitHandle, task)
	}, true
}

// GoalEditTarget keeps notification and admission on the original task even
// if the registry changes during the write. Publish only after a successful edit.
func (r *taskRegistry) GoalEditTarget(id string) (explorationID int64, publish func(oldText, newText string), ok bool) {
	task := r.exact(id)
	if task == nil || r.execution == nil {
		return 0, nil, false
	}
	scheduler := r.execution.Scheduler
	return task.Info().ExplorationID, func(oldText, newText string) {
		task.NotifyGoalEdited(oldText, newText)
		revive(scheduler.AdmitHandle, task)
	}, true
}

// GoalDeletionTarget binds the exploration and post-delete notification to
// the same task. The caller holds the operation slot through notification.
func (r *taskRegistry) GoalDeletionTarget(id string) (explorationID int64, notify func(string), ok bool) {
	task := r.exact(id)
	if task == nil {
		return 0, nil, false
	}
	return task.Info().ExplorationID, task.NotifyGoalDeleted, true
}

// Notify looks up the handle after a successful write and releases the
// registry lock before waking it. A task removed during the write is skipped.
func (r *taskRegistry) Notify(id string) {
	if task := r.exact(id); task != nil {
		task.Notify()
	}
}

// CommitTaskLLMState publishes a committed provider chain to the live handle.
// It returns false when the task was removed while the commit was running.
func (r *taskRegistry) CommitTaskLLMState(id string, state LLMState) bool {
	published := false
	r.write(func(tasks registryWriter) {
		if task := tasks.Get(id); task != nil {
			task.SetTaskLLMState(state)
			published = true
		}
	})
	return published
}

// Touch records activity for one exact live task. The caller publishes any
// committed audit row itself, so this only updates the runtime's activity clock.
func (r *taskRegistry) Touch(id string) {
	exec := r.execution
	if exec == nil || exec.Engine == nil {
		return
	}
	if task := r.exact(id); task != nil {
		exec.Engine.Touch(task)
	}
}

// EmitActivity persists and broadcasts one runtime activity record.
func (r *taskRegistry) EmitActivity(id string, activity Activity) (dto.Activity, error) {
	exec := r.execution
	if exec == nil || exec.Engine == nil {
		return dto.Activity{}, errExecutionUnavailable
	}
	task := r.exact(id)
	if task == nil {
		return dto.Activity{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	return exec.Engine.EmitActivity(task, activity), nil
}

// CommitMetadata orders name and pin changes with other task state writes.
// A missing row or a task removed during the commit leaves nothing to publish.
func (r *taskRegistry) CommitMetadata(id string, commit func() (*dto.TaskMetadata, error)) (bool, error) {
	defer r.lockStateChange()()
	metadata, err := commit()
	if err != nil || metadata == nil {
		return false, err
	}
	task := r.exact(id)
	if task == nil {
		return false, nil
	}
	task.SetMetadata(*metadata)
	return true, nil
}

// CommitCategoryChange orders persistence and publication with task metadata
// writes and reassignment. A nil category means deletion. A failed commit
// leaves live state unchanged; the component owns the Store operation.
func (r *taskRegistry) CommitCategoryChange(id int64, commit func() (*dto.TaskCategory, error)) error {
	defer r.lockStateChange()()
	category, err := commit()
	if err != nil {
		return err
	}
	r.read(func(tasks registryView) {
		for _, task := range tasks.List() {
			task.UpdateCategory(func(currentID *int64, name string) (*int64, string) {
				if currentID == nil || *currentID != id {
					return currentID, name
				}
				if category == nil {
					return nil, ""
				}
				return currentID, category.Name
			})
		}
	})
	return nil
}

// CommitCategoryAssignment serializes a single or batch assignment with category
// changes and task metadata writes. The commit returns only persisted task IDs
// and the category name. Resolve handles after commit, then release the registry
// read lock before updating them, preserving the assignment lock order.
func (r *taskRegistry) CommitCategoryAssignment(categoryID *int64, commit func() ([]string, string, error)) error {
	defer r.lockStateChange()()
	ids, name, err := commit()
	if err != nil {
		return err
	}
	var handles []Handle
	r.read(func(tasks registryView) {
		for _, id := range ids {
			if task := tasks.Get(id); task != nil {
				handles = append(handles, task)
			}
		}
	})
	for _, task := range handles {
		task.UpdateCategory(func(*int64, string) (*int64, string) {
			if categoryID == nil {
				return nil, name
			}
			id := *categoryID
			return &id, name
		})
	}
	return nil
}

// CommitCompanyDeletion orders persistence and live association publication with
// task creation. The component supplies the Store operation; this runtime owns
// the shared lock and publishes only after that operation succeeds.
func (r *taskRegistry) CommitCompanyDeletion(id int64, commit func() (int64, error)) (int64, error) {
	defer r.lockCompanyChange()()
	assetsDeleted, err := commit()
	if err != nil {
		return 0, err
	}
	r.write(func(tasks registryWriter) {
		for _, task := range tasks.List() {
			task.UpdateCompanyIDs(func(ids []int64) []int64 {
				remaining := make([]int64, 0, len(ids))
				for _, companyID := range ids {
					if companyID != id {
						remaining = append(remaining, companyID)
					}
				}
				return remaining
			})
		}
	})
	return assetsDeleted, nil
}

// Removal and archiving use the same barrier and drain budget.
func (r *taskRegistry) BeginDelete(id string) bool {
	return r.execution != nil && r.execution.Scheduler.BeginDelete(id)
}

func (r *taskRegistry) AbortDelete(id string) {
	if r.execution != nil {
		r.execution.Scheduler.AbortDelete(id)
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
	r.write(func(w registryWriter) {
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

// drain gives execution, chat and side questions one shared time budget.
type drain struct {
	Chat          ChatTurns
	Runs          *runState
	SideQuestions func(context.Context, string) error
}

func (d drain) Wait(ctx context.Context, id, busyMessage string) error {
	d.Chat.Cancel(id, apperrors.AbortTaskDeleted)
	drainCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := d.waitIdle(drainCtx, id); err != nil {
		return errors.New(busyMessage)
	}
	return d.SideQuestions(drainCtx, id)
}

func (d drain) waitIdle(ctx context.Context, id string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		busy := d.Chat.Busy(id)
		if d.Runs.InflightCount(id) == 0 && !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
