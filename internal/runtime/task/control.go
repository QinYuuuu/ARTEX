package task

import (
	"context"
	"errors"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// PauseCause names the reason a runtime pause is requested. The task loop adapter
// maps it to the engine's existing cancellation cause.
type PauseCause int

const (
	PauseByUser PauseCause = iota
	PauseByOrchestrator
	PauseOnReload
)

// Activity is the runtime-owned subset of an activity record. The loop
// adapter converts it to and from the persistence/broadcast representation.
type Activity struct {
	Worker   string
	Kind     string
	Summary  string
	Detail   string
	Metadata []byte
	IsError  bool
}

// LLMState is the live provider-chain state attached to one task handle.
type LLMState struct {
	ProfileID      *int64
	ProfileIDs     []int64
	ActiveID       *int64
	ChainRevision  int64
	FailoverState  string
	FailoverReason string
}

// LifecycleState is the live lifecycle snapshot task control needs. Terminal is
// derived from the same status snapshot as the pause and queue flags.
type LifecycleState struct {
	Status   string
	Paused   bool
	Queued   bool
	Terminal bool
}

// Lifecycle is the complete mutable lifecycle published to a live handle.
// Zero times mean the value is unset (no queue position / not completed).
type Lifecycle struct {
	Status      string
	Paused      bool
	Queued      bool
	QueuedAt    time.Time
	QueueMode   string
	CompletedAt time.Time
	FirstRunAt  time.Time
	DeadlineAt  time.Time
}

// CommitPause keeps validation, the temporary execution barrier and publication
// under one admission lock. A failed write undoes only a newly installed pause.
func (r *taskRegistry) CommitPause(id string, cause PauseCause, validate func(LifecycleState) error, commit func(int64) (string, error)) error {
	exec := r.execution
	if exec == nil || exec.Engine == nil || exec.RequestReconcile == nil ||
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
	exec.RequestReconcile()
	return nil
}

// ResumePaused delegates validation and admission together to the scheduler.
func (r *taskRegistry) ResumePaused(id string, validate func(LifecycleState) error) (bool, error) {
	exec := r.execution
	if exec == nil || exec.Admission == nil {
		return false, errExecutionUnavailable
	}
	task := r.exact(id)
	if task == nil {
		return false, errors.New("task not found")
	}
	return exec.Admission.ResumePaused(task, validate)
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

// Reconcile asks the scheduler to re-evaluate concurrency after a live change.
func (r *taskRegistry) Reconcile() {
	if r.execution == nil || r.execution.RequestReconcile == nil {
		return
	}
	r.execution.RequestReconcile()
}

// OrderedIDs snapshots task membership without resolving agents or exposing
// live handles to a component.
func (r *taskRegistry) OrderedIDs() []string {
	tasks := r.Ordered()
	ids := make([]string, len(tasks))
	for i, task := range tasks {
		ids[i] = task.TaskID()
	}
	return ids
}

// LLMRecoveryTarget observes the revision accepted by the live task. A
// concurrent manual switch may already have superseded the row just loaded.
func (r *taskRegistry) LLMRecoveryTarget(id string) (int64, LLMState, bool) {
	task := r.exact(id)
	if task == nil || task.LifecycleState().Terminal {
		return 0, LLMState{}, false
	}
	return task.Info().ExplorationID, task.TaskLLMState(), true
}

// TaskLLMState reads the live provider chain for one exact task.
func (r *taskRegistry) TaskLLMState(id string) (LLMState, bool) {
	task := r.exact(id)
	if task == nil {
		return LLMState{}, false
	}
	return task.TaskLLMState(), true
}

// CommitTaskLLMState publishes a committed provider chain to the live handle.
// It returns false when the task was removed while the commit was running.
func (r *taskRegistry) CommitTaskLLMState(id string, state LLMState) bool {
	published := false
	r.Write(func(tasks Writer) {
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
