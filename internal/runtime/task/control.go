package task

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// PauseCause names the reason a runtime pause is requested. The server adapter
// maps it to the engine's existing cancellation cause.
type PauseCause int

const (
	PauseByUser PauseCause = iota
	PauseByOrchestrator
)

// Activity is the runtime-owned subset of an activity record. The server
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
// derived by the handle so the runtime does not import the database package.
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

// AgentControl is the subset of live work control exposed to task agents.
type AgentControl interface {
	EmitActivity(Handle, Activity) dto.Activity
	KillWork(intentID int64) error
	SteerWork(intentID int64, message string) error
}

// EngineControl is the live-engine surface used by task execution control.
// Implementations expose engine primitives; ordering and compensation live in
// this package.
type EngineControl interface {
	IsDeleting(string) bool
	IsPaused(string) bool
	Settling(string) bool
	Pause(string, PauseCause)
	Resume(Handle)
	ControlWork(context.Context, int64, string) error
	RunDetachedIntent(context.Context, Handle, int64, string, string, string) error
	CancelWorkerSide(string, int64, int64)
	EmitActivity(Handle, Activity) dto.Activity
	Touch(Handle)
}

// Scheduler serializes pause against admission and reacts to lifecycle changes.
type Scheduler interface {
	WithLock(func() error) error
	Reconcile()
}

// PauseTask pauses one live task. It re-resolves the handle under the scheduler
// lock so a delete barrier installed while waiting cannot be bypassed.
func (r *Registry) PauseTask(id string) (dto.TaskControlResult, error) {
	return r.PauseTaskWithCause(id, PauseByUser)
}

// PauseTaskWithCause is shared with orchestration-triggered pauses.
func (r *Registry) PauseTaskWithCause(id string, cause PauseCause) (dto.TaskControlResult, error) {
	return PauseTask(r, r.execution, id, cause)
}

// PauseTask applies the pause orchestration to an explicit registry and
// resource set. It supports owners that have not published an HTTP binding yet
// (for example the orchestration pause tool).
func PauseTask(registry *Registry, exec *Execution, id string, cause PauseCause) (dto.TaskControlResult, error) {
	if registry == nil || exec == nil || exec.Engine == nil || exec.Scheduler == nil ||
		exec.Storage == nil || exec.Drain.PauseChat == nil || exec.Runner == nil {
		return dto.TaskControlResult{}, errExecutionUnavailable
	}
	if registry.exact(id) == nil {
		return dto.TaskControlResult{}, errors.New("task not found")
	}
	out := dto.TaskControlResult{ID: id}
	err := exec.Scheduler.WithLock(func() error {
		current := registry.exact(id)
		if current == nil || exec.Engine.IsDeleting(id) {
			return errors.New("任务正在删除，无法控制")
		}
		release, ok := exec.Runner.BeginOperation(id)
		if !ok {
			return errors.New("任务正在删除，无法控制")
		}
		defer release()
		state := current.LifecycleState()
		if state.Terminal {
			return errors.New("终态任务不能执行暂停")
		}
		if state.Paused {
			return errors.New("任务已经暂停")
		}
		wasQueued := state.Queued
		wasEnginePaused := exec.Engine.IsPaused(id)
		exec.Engine.Pause(id, cause)
		if err := ApplyPause(registry, exec.Storage, id); err != nil {
			if !wasEnginePaused && !wasQueued {
				exec.Engine.Resume(current)
			}
			return err
		}
		// The main agent is independently cancellable. Only cancel its current
		// turn after the persistent pause commits, so a failed control request is
		// fully compensated and does not lose an otherwise valid turn.
		exec.Drain.PauseChat(id)
		out.Paused, out.Status = true, "paused"
		exec.Scheduler.Reconcile()
		return nil
	})
	if err != nil {
		return dto.TaskControlResult{}, err
	}
	log.Printf("[task] #%s 已暂停", id)
	return out, nil
}

// ResumeTask admits one paused task through the shared scheduler. The paused
// precondition is rechecked under the scheduler lock by the admission owner.
func (r *Registry) ResumeTask(id string) (dto.TaskControlResult, error) {
	exec := r.execution
	if exec == nil || exec.Admission.ResumePaused == nil {
		return dto.TaskControlResult{}, errExecutionUnavailable
	}
	task := r.exact(id)
	if task == nil {
		return dto.TaskControlResult{}, errors.New("task not found")
	}
	queued, err := exec.Admission.ResumePaused(task)
	if err != nil {
		return dto.TaskControlResult{}, err
	}
	status := "running"
	if queued {
		status = "queued"
	}
	log.Printf("[task] #%s 已继续", id)
	return dto.TaskControlResult{ID: id, Queued: queued, Status: status}, nil
}

// WorkerGate applies the lifecycle gates that precede a worker message. It
// returns conflict errors directly so the component keeps their HTTP meaning.
func (r *Registry) WorkerGate(id string) error {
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
func (r *Registry) RunDetachedIntent(ctx context.Context, id string, iid int64, requestID, message, agentMessage string) error {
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
func (r *Registry) ControlWork(ctx context.Context, intentID int64, action string) error {
	exec := r.execution
	if exec == nil || exec.Engine == nil {
		return errExecutionUnavailable
	}
	return exec.Engine.ControlWork(ctx, intentID, action)
}

// CancelWorkerSide stops side questions attached to one worker intent.
func (r *Registry) CancelWorkerSide(id string, expID, iid int64) {
	if r.execution == nil || r.execution.Engine == nil {
		return
	}
	r.execution.Engine.CancelWorkerSide(id, expID, iid)
}

// NotifyCancelled wakes the task planner with one cancelled-intent trigger.
func (r *Registry) NotifyCancelled(id string, iid int64, summary, reason string) {
	task := r.exact(id)
	if task == nil {
		return
	}
	task.NotifyCancelled(iid, summary, reason)
}

// Reconcile asks the scheduler to re-evaluate concurrency after a live change.
func (r *Registry) Reconcile() {
	if r.execution == nil || r.execution.Scheduler == nil {
		return
	}
	r.execution.Scheduler.Reconcile()
}

// OrderedIDs snapshots task membership without resolving agents or exposing
// live handles to a component.
func (r *Registry) OrderedIDs() []string {
	tasks := r.Ordered()
	ids := make([]string, len(tasks))
	for i, task := range tasks {
		ids[i] = task.TaskID()
	}
	return ids
}

// LLMRecoveryTarget observes the revision accepted by the live task. A
// concurrent manual switch may already have superseded the row just loaded.
func (r *Registry) LLMRecoveryTarget(id string) (int64, LLMState, bool) {
	task := r.exact(id)
	if task == nil || task.LifecycleState().Terminal {
		return 0, LLMState{}, false
	}
	return task.Info().ExplorationID, task.TaskLLMState(), true
}

// TaskLLMState reads the live provider chain for one exact task.
func (r *Registry) TaskLLMState(id string) (LLMState, bool) {
	task := r.exact(id)
	if task == nil {
		return LLMState{}, false
	}
	return task.TaskLLMState(), true
}

// CommitTaskLLMState publishes a committed provider chain to the live handle.
// It returns false when the task was removed while the commit was running.
func (r *Registry) CommitTaskLLMState(id string, state LLMState) bool {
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
func (r *Registry) Touch(id string) {
	exec := r.execution
	if exec == nil || exec.Engine == nil {
		return
	}
	if task := r.exact(id); task != nil {
		exec.Engine.Touch(task)
	}
}

// EmitActivity persists and broadcasts one runtime activity record.
func (r *Registry) EmitActivity(id string, activity Activity) (dto.Activity, error) {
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
