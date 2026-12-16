package task

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
)

// scheduler serializes admission, FIFO promotion and deletion on the registry's
// admission lock. Execution barriers and counters belong to this application's runs.
type scheduler struct {
	Runs             *runState
	engine           *engine
	Store            db.TaskStore
	Settings         db.SettingsStore
	Nodes            db.ExplorationNodeStore
	Edges            db.ExplorationEdgeStore
	decompose        func(context.Context, dto.TaskInfo) []dto.GoalInput
	Events           *explorationruntime.Publisher
	Deadlines        *deadlines
	requestReconcile func(func())
}

func (s *scheduler) Engine() Engine   { return s.engine }
func (s *scheduler) WorkerCount() int { return settingsruntime.Workers(s.Settings) }

// admissionState captures one request under the registry's admission lock.
type admissionState struct {
	Lifecycle    LifecycleSnapshot
	EnginePaused bool
	Started      bool
	Ready        bool
	Limited      bool
	Limit        int
	Running      int
	ReadyBacklog bool
}

type queueReason uint8

const (
	admitNow queueReason = iota
	modelUnavailable
	readyBacklog
	atCapacity
)

type admissionDecision struct {
	Status          string
	Reason          queueReason
	Pause           bool
	ResumeOnFailure bool
}

// CanWake avoids scanning the queue for work added to an admitted task.
// Lowering the limit must not park its already-running loops.
func (a admissionState) CanWake() bool {
	l := a.Lifecycle
	return a.Started && !l.Paused && !a.EnginePaused && !l.Queued &&
		!dto.IsTaskTerminal(l.Status) && (!a.Limited || a.Ready)
}

// Decide computes the transition without touching the engine or persistence.
// A wake-up still requires a compare-and-commit against the observed status.
func (a admissionState) Decide() admissionDecision {
	l := a.Lifecycle
	d := admissionDecision{Status: l.Status}
	if a.CanWake() {
		return d
	}
	if a.Limited {
		switch {
		case !a.Ready:
			d.Reason = modelUnavailable
		case a.ReadyBacklog:
			d.Reason = readyBacklog
		case a.Running >= a.Limit:
			d.Reason = atCapacity
		}
	}
	terminal := dto.IsTaskTerminal(l.Status)
	if terminal {
		d.Status = "running"
	}
	held := l.Paused || a.EnginePaused || l.Queued
	d.Pause = held || terminal || d.Reason != admitNow
	d.ResumeOnFailure = !held
	return d
}

// resumeAdmissionMode preserves the original first-run mode across repeated
// admissions. Legacy queued rows have no queue_mode, so their graph decides.
func (s *scheduler) resumeAdmissionMode(t taskstate.Handle) string {
	if t == nil {
		return "resume"
	}
	lifecycle := t.SnapshotLifecycle()
	if lifecycle.QueueMode == "bootstrap" {
		return "bootstrap"
	}
	if lifecycle.FirstRunAt != 0 {
		return "resume"
	}
	// A failed lookup must not cause a second round of goal creation.
	goals, err := s.Nodes.ListByKind(t.Info().ExplorationID, db.KindGoal, 1)
	if err == nil && len(goals) == 0 {
		return "bootstrap"
	}
	return "resume"
}

func (s *scheduler) occupiesConcurrencySlot(t taskstate.Handle) bool {
	if t == nil {
		return false
	}
	id := t.TaskID()
	lifecycle := t.LifecycleState()
	if lifecycle.Queued || lifecycle.Paused || lifecycle.Terminal {
		return false
	}
	// Deletion temporarily pauses execution but has not committed yet. Preserve
	// the task's slot until PostgreSQL deletion succeeds; otherwise FIFO promotion
	// during the drain window could over-admit if deletion later aborts and the
	// persisted running task is restored.
	if s.Runs.IsDeleting(id) {
		return true
	}
	return !s.Runs.IsPaused(id) && (s.engine.ReadyForTask(t) || s.Runs.ActiveLLMCalls(id) > 0)
}

func (s *scheduler) runningTaskCount(excludeID string) int {
	count := 0
	for _, task := range s.Runs.Index.Ordered() {
		if task.TaskID() != excludeID && s.occupiesConcurrencySlot(task) {
			count++
		}
	}
	return count
}

// Admit captures the exact task before waiting for the admission lock.
func (s *scheduler) Admit(id, mode string) (bool, error) {
	return s.admit(s.Runs.Index.Exact(id), mode, false)
}

// Pause preserves the user-facing error messages for both task control paths.
func Pause(scheduler Scheduler, id string, cause PauseCause) error {
	err := scheduler.CommitPause(id, cause)
	switch {
	case errors.Is(err, ErrTaskTerminal):
		return errors.New("终态任务不能执行暂停")
	case errors.Is(err, ErrTaskAlreadyPaused):
		return errors.New("任务已经暂停")
	case err != nil:
		return err
	}
	log.Printf("[task] #%s 已暂停", id)
	return nil
}

// CommitPause keeps validation, the temporary execution barrier and publication
// under one admission lock. A failed write undoes only a newly installed pause.
func (s *scheduler) CommitPause(id string, cause PauseCause) error {
	if s.engine == nil || s.Store == nil || s.engine.chat == nil {
		return errExecutionUnavailable
	}
	if s.Runs.Index.Exact(id) == nil {
		return errors.New("task not found")
	}
	defer s.Runs.Index.LockAdmission()()
	current := s.Runs.Index.Exact(id)
	if current == nil || s.engine.IsDeleting(id) {
		return errors.New("任务正在删除，无法控制")
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return errors.New("任务正在删除，无法控制")
	}
	defer release()
	state := current.LifecycleState()
	if state.Terminal {
		return ErrTaskTerminal
	}
	if state.Paused {
		return ErrTaskAlreadyPaused
	}
	wasEnginePaused := s.engine.IsPaused(id)
	s.engine.Pause(id, cause)
	if err := applyPause(s.Runs.Index, s.Store.ApplyTaskPause, id); err != nil {
		if !wasEnginePaused && !state.Queued {
			s.engine.Resume(current)
		}
		return err
	}
	// The main agent is independently cancellable. Only cancel its current
	// turn after the persistent pause commits, so a failed control request is
	// fully compensated and does not lose an otherwise valid turn.
	s.engine.chat.Cancel(id, apperrors.AbortChatPausedWithTask)
	s.Reconcile()
	return nil
}

// ResumePaused is the task-control resume path. The paused precondition is
// checked under the same scheduler lock as admission so a concurrent pause,
// dequeue or FIFO promotion cannot leave database and runtime state divergent.
func (s *scheduler) ResumePaused(id string) (queued bool, err error) {
	return s.admit(s.Runs.Index.Exact(id), "resume", true)
}

func (s *scheduler) admit(t taskstate.Handle, mode string, requirePaused bool) (queued bool, err error) {
	if t == nil {
		return false, errors.New("task not found")
	}
	id := t.TaskID()
	if mode != "bootstrap" {
		mode = "resume"
	}
	s.Runs.Index.WithAdmission(func() {
		queued, err = s.admitLocked(t, id, mode, requirePaused)
	})
	return queued, err
}

func (s *scheduler) admitLocked(t taskstate.Handle, id, mode string, requirePaused bool) (bool, error) {
	// A deletion may have completed while waiting for admission. Even if the ID
	// is back in the registry after restore, the captured handle is stale.
	if s.Runs.Index.Exact(id) != t || s.Runs.IsDeleting(id) {
		return false, errors.New("task is being deleted")
	}
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return false, errors.New("task is being deleted")
	}
	defer release()
	lifecycle := t.SnapshotLifecycle()
	if requirePaused {
		if dto.IsTaskTerminal(lifecycle.Status) {
			return false, ErrTaskTerminal
		}
		if !lifecycle.Paused {
			return false, ErrTaskNotPaused
		}
		mode = s.resumeAdmissionMode(t)
	}
	enabled, limit := settingsruntime.ConcurrencyLimit(s.Settings)
	state := admissionState{
		Lifecycle:    lifecycle,
		EnginePaused: s.Runs.IsPaused(id),
		Started:      s.Runs.Started(id),
		Ready:        s.engine.ReadyForTask(t),
		Limited:      enabled,
		Limit:        limit,
	}
	if lifecycle.Queued {
		// Repeated admissions preserve bootstrap, including legacy rows.
		switch lifecycle.QueueMode {
		case "bootstrap":
			mode = "bootstrap"
		case "":
			mode = s.resumeAdmissionMode(t)
		}
	}

	if state.CanWake() {
		mode = "resume"
	} else if enabled {
		state.ReadyBacklog = s.hasReadyQueuedTask(id)
		state.Running = s.runningTaskCount(id)
	}
	decision := state.Decide()
	shouldQueue := decision.Reason != admitNow

	// Install the execution barrier before reviving a terminal/paused task. Without
	// this ordering, its already-running worker loops can claim the newly-opened
	// intent in the gap between status=running and queued=true.
	if decision.Pause {
		s.Runs.Pause(id, &apperrors.AbortCause{
			Code: "queued_for_admission", Short: "任务等待运行准入",
			Text: "任务正在等待并发队列或准入状态提交，本次执行已停止；只有获得运行槽后才会重新领取意图",
		})
	}

	if err := applyAdmission(s.Runs.Index, s.Store, id, lifecycle.Status, decision.Status, shouldQueue, mode, lifecycle.Queued); err != nil {
		if decision.ResumeOnFailure {
			s.Runs.Resume(t)
		}
		return false, err
	}
	if lifecycle.Status == "timeout" && decision.Status == "running" {
		// ApplyTaskAdmission reset this timed-out run's persisted clock. Clear the
		// matching deadline gates before either parking it in FIFO or starting work;
		// otherwise the old settling flag would make every worker skip forever.
		s.Deadlines.Reset(id)
	}
	if shouldQueue {
		if !lifecycle.Queued {
			s.emitQueued(t, decision.Reason, limit)
		}
		return true, nil
	}
	s.startAdmittedTask(t, mode)
	return false, nil
}

func (s *scheduler) emitQueued(t taskstate.Handle, reason queueReason, limit int) {
	summary := fmt.Sprintf("已排队：达到并发上限 %d，等待空位后自动开始", limit)
	switch reason {
	case modelUnavailable:
		summary = "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始"
	case readyBacklog:
		summary = "已排队：已有更早的任务等待运行，将按 FIFO 顺序自动开始"
	}
	s.Events.Emit(t.Info(), dto.ActivityEvent{Worker: "system", Kind: "text", Summary: summary})
}

func (s *scheduler) hasReadyQueuedTask(excludeID string) bool {
	for _, task := range s.Runs.Index.Ordered() {
		lifecycle := task.LifecycleState()
		if task.TaskID() != excludeID && lifecycle.Queued && !lifecycle.Paused && !lifecycle.Terminal && s.engine.ReadyForTask(task) {
			return true
		}
	}
	return false
}

// BeginDelete serializes the delete barrier with pause, resume, admission,
// and FIFO reconciliation. Every lifecycle path rechecks deleting after taking
// the admission lock, so none can commit a contradictory state once this returns.
func (s *scheduler) BeginDelete(taskID string) bool {
	var started bool
	s.Runs.Index.WithAdmission(func() { started = s.Runs.BeginDelete(taskID) })
	return started
}

// AbortDelete restores the execution barrier from the committed task row,
// not from the in-memory state observed before deletion began. Keeping the task
// paused on an unreadable row is conservative: a later explicit resume can
// safely recover it without allowing work to escape an uncertain delete.
func (s *scheduler) AbortDelete(taskID string) {
	s.Runs.Index.WithAdmission(func() { s.abortDeleteLocked(taskID) })
}

func (s *scheduler) abortDeleteLocked(taskID string) {
	keepPaused := true
	if id, err := strconv.ParseInt(taskID, 10, 64); err == nil && s.Store != nil {
		if persisted, getErr := s.Store.GetTask(id); getErr == nil && persisted != nil {
			keepPaused = persisted.Paused || persisted.Queued
		} else if task := s.Runs.Index.Exact(taskID); task != nil {
			state := task.LifecycleState()
			keepPaused = state.Paused || state.Queued
			if getErr != nil {
				log.Printf("[task-delete] task %s 读取持久状态失败，使用内存状态恢复屏障: %v", taskID, getErr)
			}
		} else if getErr == nil {
			// The request targeted a task that does not exist. Do not retain a
			// synthetic pause entry after releasing its temporary delete barrier.
			keepPaused = false
		}
	}
	s.Runs.AbortDelete(taskID, keepPaused)
}

// GoalAdditionTarget captures the task before the write. Publish a single
// goal event before resuming the task, even if the active selection changed.
func (s *scheduler) GoalAdditionTarget(id string) (explorationID int64, publish func(text string), ok bool) {
	task := s.Runs.Index.Exact(id)
	if task == nil {
		return 0, nil, false
	}
	return task.Info().ExplorationID, func(text string) {
		task.NotifyGoal([]string{text})
		s.revive(task)
	}, true
}

// GoalEditTarget keeps notification and admission on the original task even
// if the registry changes during the write. Publish only after a successful edit.
func (s *scheduler) GoalEditTarget(id string) (explorationID int64, publish func(oldText, newText string), ok bool) {
	task := s.Runs.Index.Exact(id)
	if task == nil {
		return 0, nil, false
	}
	return task.Info().ExplorationID, func(oldText, newText string) {
		task.NotifyGoalEdited(oldText, newText)
		s.revive(task)
	}, true
}

// GoalDeletionTarget binds the exploration and post-delete notification to
// the same task. The caller holds the operation slot through notification.
func (s *scheduler) GoalDeletionTarget(id string) (explorationID int64, notify func(string), ok bool) {
	task := s.Runs.Index.Exact(id)
	if task == nil {
		return 0, nil, false
	}
	return task.Info().ExplorationID, task.NotifyGoalDeleted, true
}

// revive is best effort because the goal write has already committed.
func (s *scheduler) revive(task taskstate.Handle) {
	if task == nil {
		return
	}
	if _, err := s.admit(task, "resume", false); err != nil {
		log.Printf("[revive] task %s 恢复失败: %v", task.TaskID(), err)
	}
}

// Reconcile submits work to the application job manager. Pause can request
// a pass while still holding the lock needed by ReconcileNow.
func (s *scheduler) Reconcile() {
	s.requestReconcile(s.ReconcileNow)
}

// ReconcileNow runs one synchronous pass for startup and periodic jobs.
func (s *scheduler) ReconcileNow() {
	s.Runs.Index.WithAdmission(s.reconcileLocked)
}

func (s *scheduler) reconcileLocked() {
	enabled, limit := settingsruntime.ConcurrencyLimit(s.Settings)

	// A task whose provider chain becomes unavailable cannot do useful work and
	// must not reserve a limited running slot forever. Park it persistently so a
	// later profile edit/recovery can re-enter through the same FIFO path.
	if enabled {
		for _, task := range s.Runs.Index.Ordered() {
			id := task.TaskID()
			lifecycle := task.LifecycleState()
			if lifecycle.Queued || lifecycle.Paused || s.Runs.IsPaused(id) || s.Runs.IsDeleting(id) ||
				lifecycle.Terminal || s.engine.ReadyForTask(task) || s.Runs.ActiveLLMCalls(id) > 0 {
				continue
			}
			mode := s.resumeAdmissionMode(task)
			s.Runs.Pause(id, &apperrors.AbortCause{
				Code: "llm_unavailable_queued", Short: "LLM 不可用，任务进入等待队列",
				Text: "任务当前无法解析可运行的 Planner/Worker LLM，已释放并发槽；配置恢复后按队列顺序继续",
			})
			if err := enqueue(s.Runs.Index, s.Store, id, mode); err != nil {
				s.Runs.Resume(task)
				log.Printf("[concurrency] task %s 因 LLM 不可用入队失败: %v", id, err)
				continue
			}
			s.emitQueued(task, modelUnavailable, limit)
		}
	}

	queued := s.promotionCandidates()
	slots := len(queued)
	if enabled {
		slots = limit - s.runningTaskCount("")
	}
	for _, task := range queued {
		if slots <= 0 {
			break
		}
		if s.promoteQueuedTask(task, enabled) {
			slots--
		}
	}
}

// promoteQueuedTask runs under the admission lock. Only a committed promotion takes a slot.
func (s *scheduler) promoteQueuedTask(task taskstate.Handle, limited bool) bool {
	// Terminal writers do not take the admission lock. Never use a terminal status as
	// the expected status for promotion. applyAdmission checks later races.
	lifecycle := task.SnapshotLifecycle()
	if !eligibleForPromotion(lifecycle) || (limited && !s.engine.ReadyForTask(task)) {
		return false
	}
	mode := lifecycle.QueueMode
	if mode != "bootstrap" && mode != "resume" {
		mode = s.resumeAdmissionMode(task)
	}
	id := task.TaskID()
	release, ok := s.engine.BeginOperation(id)
	if !ok {
		return false
	}
	defer release()
	if err := applyAdmission(s.Runs.Index, s.Store, id, lifecycle.Status, lifecycle.Status, false, mode, false); err != nil {
		return false
	}
	s.startAdmittedTask(task, mode)
	return true
}

// eligibleForPromotion must be checked again on a fresh snapshot before
// committing. A deadline can expire while the scheduler processes the queue.
func eligibleForPromotion(l LifecycleSnapshot) bool {
	return l.Queued && !l.Paused && !dto.IsTaskTerminal(l.Status)
}

// promotionCandidates sorts detached keys so concurrent status changes cannot
// change the comparison during the sort. Older rows have only creation seconds.
func (s *scheduler) promotionCandidates() []taskstate.Handle {
	// Capture membership under the registry lock and release it before
	// reading individual lifecycles. Display order and pinning are irrelevant.
	var tasks []taskstate.Handle
	s.Runs.Index.Read(func(v taskstate.View) { tasks = v.List() })
	type entry struct {
		task taskstate.Handle
		id   string
		at   int64
	}
	var queue []entry
	for _, task := range tasks {
		l := task.SnapshotLifecycle()
		if !eligibleForPromotion(l) {
			continue
		}
		at := l.QueuedAt
		if at == 0 {
			at = task.Info().CreatedAt * int64(time.Second)
		}
		queue = append(queue, entry{task: task, id: task.TaskID(), at: at})
	}
	slices.SortStableFunc(queue, func(a, b entry) int {
		if a.at != b.at {
			return cmp.Compare(a.at, b.at)
		}
		// Numeric task IDs are monotonic, including within the same second.
		x, xErr := strconv.ParseInt(a.id, 10, 64)
		y, yErr := strconv.ParseInt(b.id, 10, 64)
		if xErr == nil && yErr == nil {
			return cmp.Compare(x, y)
		}
		return cmp.Compare(a.id, b.id)
	})
	for i, item := range queue {
		tasks[i] = item.task
	}
	return tasks[:len(queue)]
}

func (s *scheduler) startAdmittedTask(t taskstate.Handle, mode string) {
	id := t.TaskID()
	if mode == "bootstrap" {
		_, finish, ok := s.Runs.Users.Begin(s.engine.appCtx)
		if !ok {
			return
		}
		release, ok := s.engine.BeginOperation(id)
		if !ok {
			finish()
			return
		}
		// A first-run task may have kept the execution pause barrier while waiting
		// in the concurrency queue. Clear it only after operation admission, or
		// bootstrapTask's first ExecContext call would return a cancelled
		// context and silently strand the dequeued task.
		if s.Runs.IsPaused(id) {
			s.Runs.Resume(t)
		}
		go func() {
			defer finish()
			defer release()
			s.bootstrapTask(t)
		}()
		return
	}
	s.engine.run(t)
	s.Runs.Resume(t)
	// run returns early for an already-started task. Explicitly ensure a timeout
	// coordinator exists after resume; Reset cleared the completed
	// coordinator's marker and the next real call will stamp a fresh deadline.
	s.engine.startDeadline(t)
}

// bootstrapTask runs within the bootstrap operation reserved by admission.
// A pause or delete during round zero must not start the planner and workers.
func (s *scheduler) bootstrapTask(t taskstate.Handle) {
	if t == nil {
		return
	}
	info := t.Info()
	ctx := s.Runs.ExecContext(s.engine.appCtx, info.ID)
	if ctx.Err() != nil || s.Runs.IsDeleting(info.ID) {
		return
	}
	s.Events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "round",
		Summary: "第 0 轮目标拆解"})
	goals := s.decompose(ctx, info)
	summaries := s.initializeGoals(info, goals)
	if ctx.Err() != nil || s.Runs.IsDeleting(info.ID) {
		return
	}
	for _, summary := range summaries {
		s.Events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.Runs.IsDeleting(info.ID) {
		return
	}
	s.engine.run(t)
}
