package taskloop

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/harness"
)

// Workers runs both pool claims and detached turns through the same
// execution, retry and settlement path.
type Workers struct {
	*Resources
	Control    *taskruntime.WorkControl
	RetryRules func() (intent, empty dto.RetryRule)
}

func (e *Workers) Loop(ctx context.Context, t taskruntime.Handle, name string) {
	id := t.TaskID()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_, worker := e.Resolve(t)
		if worker == nil {
			if sleepCtx(ctx, 1500*time.Millisecond) {
				return
			}
			continue
		}
		if e.Runs.IsPaused(id) || e.Runs.IsDeleting(id) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // user-paused: don't claim/execute intents
		}
		if e.Deadlines.IsSettling(id) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // 任务超时收尾中:不再领新意图(在跑的自行收尾,协调器等其 drain)
		}
		if dto.IsTaskTerminal(e.Runs.Registry.LifecycleStatus(id)) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // 任务已终态(done/failed/timeout):停止领取遗留意图,别在完成后空跑 frontier
		}
		if !e.Runs.BeginTaskOperation(id) {
			// The delete may roll back. Only task cancellation ends this loop.
			continue
		}
		claimed := e.runWorkerStep(ctx, t, name, worker)
		e.Runs.EndTaskOperation(id)
		if !claimed && sleepCtx(ctx, 800*time.Millisecond) {
			return
		}
	}
}

// runWorkerStep claims one intent from the frontier and fully settles it via
// runIntent. Returns false when nothing was claimable. The pool worker loop is its
// only caller.
func (e *Workers) runWorkerStep(ctx context.Context, t taskruntime.Handle, name string, worker *agent.Worker) bool {
	intent := e.Intents.ClaimNext(t.Info().ExplorationID, name)
	if intent == nil {
		return false
	}
	log.Printf("[worker %s] task %s 领取意图 #%d", name, t.TaskID(), intent.ID)
	return e.runIntent(ctx, t, name, worker, intent, "", "")
}

// runIntent executes and fully settles one already-claimed (state=running) intent.
// Both the pool worker loop (via runWorkerStep) and the human-message handler (via
// RunDetachedIntent, a dedicated goroutine outside the worker pool) call it, so the
// execute/retry/state-write logic lives in exactly one place. A non-empty message
// is injected as this turn's input through ExecuteWithMessage; requestID keys the
// transcript marker that dedups re-injection across model_error retries. The caller
// must already hold one task-operation admission for the whole sequence so a delete
// cannot observe quiescence between the LLM return and the final DB writes.
func (e *Workers) runIntent(ctx context.Context, t taskruntime.Handle, name string, worker *agent.Worker, intent *dto.WorkerIntent, requestID, message string) bool {
	info := t.Info()
	board := agent.NewBlackboard(info.ExplorationID)
	hasChatMessage := message != ""
	e.Deadlines.Stamp(info) // 首次真正执行 → 盖 first_run_at + 算 deadline(仅带 timeout 的任务)
	e.Events.Touch(info.ID)
	emit := e.Events.AgentEmitter(info)
	ectx := e.clockCtx(e.Runs.ExecContext(ctx, info.ID), t, false) // cancellable by Pause; 带任务 deadline
	if ectx.Err() != nil || e.Runs.IsDeleting(info.ID) {
		if err := e.Intents.TransitionRunning(info.ExplorationID, intent.ID, "open"); err != nil {
			log.Printf("[worker %s] task %s 意图 #%d 领取后回退失败: %v", name, info.ID, intent.ID, err)
		}
		return true
	}
	// per-work child context so the planner's kill_work can stop just this work.
	workCtx, workCancel := context.WithCancelCause(ectx)
	e.Control.RegisterWork(intent.ID, workCancel)
	// wrap the guard hooks so steer_work can inject a mid-run course-correction
	// for THIS intent (drained before the worker's next tool call).
	iid := intent.ID
	taskEmit := func(a dto.ActivityEvent) {
		nid := iid
		a.NodeID, a.Worker = &nid, name
		e.Events.Emit(info, a)
	}
	label := fmt.Sprintf("%s · #%d", name, iid)
	workCtx = interceptruntime.WithTaskContext(workCtx, info.ID, label, func(a dto.Activity) { taskEmit(dto.ActivityEvent{Kind: a.Kind, Summary: a.Summary, Detail: a.Detail}) })
	// nudges 有意建在 model_error 重跑循环之外:空转续跑的上限是「这条意图」的总量，
	// 重跑一轮不该把额度清零重来。
	hooks := steerHooks{
		drain:  func() (string, bool) { return e.Control.DrainSteer(iid) },
		nudges: &atomic.Int64{},
		limit:  e.emptyTurnNudgeLimit(),
		label:  label,
	}
	if runner := t.Hooks(); runner != nil {
		hooks.inner = runner
	}
	wTaskID, _ := strconv.ParseInt(info.ID, 10, 64)
	execute := func() (harness.TerminalReason, agent.WriteCounts, error) {
		e.Runs.BeginLLMCall(info.ID)
		defer e.Runs.EndLLMCall(info.ID)
		if hasChatMessage {
			return worker.ExecuteWithMessage(workCtx, name, wTaskID, board, intent, hooks, emit, t.NotifyFinding, requestID, message)
		}
		return worker.Execute(workCtx, name, wTaskID, board, intent, hooks, emit, t.NotifyFinding)
	}
	reason, wrote, err := execute()
	// model_error 收场 → 额外重跑几次（退避后再试）。仅在意图仍属本 work、任务
	// 未暂停/未终止/未取消【且未进入收尾】时重试；否则让位给对应分支处理(收尾期不
	// 再重试,避免退避挤占其他 worker 的优雅收尾窗口)。
	maxRetries, retryBackoff := e.modelErrorRetryPolicy()
	for attempt := 1; attempt <= maxRetries &&
		retryableWorkerModelError(reason, err) &&
		workCtx.Err() == nil && ectx.Err() == nil && !e.Runs.IsPaused(info.ID) && !e.Deadlines.IsSettling(info.ID); attempt++ {
		log.Printf("[worker %s] task %s 意图 #%d model_error 收场，%v 后重试 (%d/%d)",
			name, info.ID, intent.ID, retryBackoff, attempt, maxRetries)
		if sleepCtx(workCtx, retryBackoff) {
			break // 退避期间被取消（终止/暂停）→ 交给下方分支处理
		}
		reason, wrote, err = execute()
	}
	// Capture kill state before detachWork cancels workCtx. kill = this work's
	// ctx was cancelled (planner kill_work) while the TASK ctx kept running; a
	// pause cancels the task ctx (ectx) instead. Checking workCtx.Err() AFTER
	// unregister would always be true (unregister cancels it) → every completed
	// work would be wrongly marked stopped.
	workCause := context.Cause(workCtx)
	killed := workCtx.Err() != nil && ectx.Err() == nil
	action, completeWork := e.Control.DetachWork(intent.ID)
	// A caller may stop waiting and release its in-memory reservation before the
	// agent honors cancellation. The named context cause remains authoritative and
	// still settles the stopped run into a recoverable state.
	if action == "" {
		switch {
		case errors.Is(workCause, agent.AbortWorkPausedByUser):
			action = "pause"
		case errors.Is(workCause, agent.AbortWorkCancelledByUser):
			action = "cancel"
		}
	}
	var controlErr error
	defer func() { completeWork(controlErr) }()
	if action == "pause" {
		controlErr = e.Intents.TransitionRunning(info.ExplorationID, intent.ID, "paused")
		if controlErr != nil {
			log.Printf("[worker %s] task %s 意图 #%d 暂停状态落库失败: %v", name, info.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s 意图 #%d 已暂停", name, info.ID, intent.ID)
		e.Events.Touch(info.ID)
		return true
	}
	if action == "cancel" {
		// Park the stopped run in paused before handing cleanup to the API. If the
		// request disconnects after cancellation, the intent remains recoverable and
		// a later cancel can finish cleanup instead of leaving a phantom running row.
		controlErr = e.Intents.TransitionRunning(info.ExplorationID, intent.ID, "paused")
		if controlErr != nil {
			log.Printf("[worker %s] task %s 意图 #%d 取消栅栏落库失败: %v", name, info.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s 意图 #%d 已停止，等待取消清理", name, info.ID, intent.ID)
		e.Events.Touch(info.ID)
		return true
	}
	// if a pause cancelled this run mid-flight, return the intent to the frontier
	// so it is re-claimed on resume — the worker will resume the prior LLM
	// conversation from its transcript instead of restarting from scratch.
	if ectx.Err() != nil && taskExecutionPaused(context.Cause(ectx)) {
		if err := e.Intents.TransitionRunning(info.ExplorationID, intent.ID, "open"); err != nil {
			log.Printf("[worker %s] task %s 意图 #%d 任务暂停回退失败: %v", name, info.ID, intent.ID, err)
		}
		return true
	}
	// 任务超时收尾的硬兜底 cancel(非 pause、非 kill)取消了本 run → 归为 exhausted(已收尾),
	// 不要误标 blocked。此时 worker 通常已在 settlement 阶段把结果写回。
	if ectx.Err() != nil && e.Deadlines.IsSettling(info.ID) {
		if err := e.Intents.TransitionRunning(info.ExplorationID, intent.ID, "exhausted"); err != nil {
			log.Printf("[worker %s] task %s 意图 #%d 超时收尾状态落库失败: %v", name, info.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s 意图 #%d 因任务超时收尾结束(exhausted)，写回 %s", name, info.ID, intent.ID, wrote)
		e.Events.Touch(info.ID)
		return true
	}
	// 任务已判完成(done via 常规路径)→ 上面 CancelExec 取消了本 run。意图结果已无意义,
	// 标 stopped(不是 blocked),别污染已完成任务的意图状态。
	if ectx.Err() != nil && dto.IsTaskTerminal(e.Runs.Registry.LifecycleStatus(info.ID)) {
		if err := e.Intents.TransitionRunning(info.ExplorationID, intent.ID, "stopped"); err != nil {
			log.Printf("[worker %s] task %s 意图 #%d 终态停止落库失败: %v", name, info.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s 意图 #%d 因任务已完成而取消(stopped)", name, info.ID, intent.ID)
		e.Events.Touch(info.ID)
		return true
	}
	// killed by the planner: mark stopped (don't write back results, don't auto-reclaim).
	if killed {
		if err := e.Intents.TransitionRunning(info.ExplorationID, intent.ID, "stopped"); err != nil {
			log.Printf("[worker %s] task %s 意图 #%d planner 停止落库失败: %v", name, info.ID, intent.ID, err)
		}
		log.Printf("[worker %s] task %s 意图 #%d 被终止(stopped)", name, info.ID, intent.ID)
		e.Events.Touch(info.ID)
		t.Notify()
		return true
	}
	if err != nil {
		log.Printf("[worker %s] intent %d: %v", name, intent.ID, err)
	}
	// terminal分流：撞步数上限 ≠ 完成。max_turns→exhausted（规划者据此知道这个方向
	// 试过但没真正做完、需换角度，而非当成已覆盖永久跳过）；出错→blocked；正常→done。
	state := "done"
	switch {
	case err != nil:
		state = "blocked"
	case reason == harness.ReasonMaxTurns:
		state = "exhausted"
		log.Printf("[worker %s] intent %d 撞步数上限(exhausted)，本次写回 %s", name, intent.ID, wrote)
	case reason == harness.ReasonTimeout:
		state = "exhausted"
		log.Printf("[worker %s] intent %d 运行超时(exhausted)，收尾后写回 %s", name, intent.ID, wrote)
	}
	if state == "blocked" && llmruntime.IsChainExhausted(err) {
		_ = e.Intents.BlockForQuota(info.ExplorationID, intent.ID)
	} else {
		if stateErr := e.Intents.TransitionRunning(info.ExplorationID, intent.ID, state); stateErr != nil {
			log.Printf("[worker %s] task %s 意图 #%d 终态 %s 落库失败: %v", name, info.ID, intent.ID, state, stateErr)
		}
	}
	log.Printf("[worker %s] task %s 意图 #%d 结束: %s (写回 %s)", name, info.ID, intent.ID, state, wrote)
	e.Events.Touch(info.ID)
	t.NotifyDone(intent.ID) // results changed the graph -> wake the planner (with the just-finished intent id)
	return true
}

// RunDetachedIntent runs one paused intent OUTSIDE the worker pool in its own
// goroutine — the human-message path. It transitions the intent paused->running
// itself (never through 'open'), so the pool, which only claims 'open', can never
// race it; the "at most one run per intent" invariant still holds because winning
// the CAS is the sole entry and work[intentID] was cleared when the pause settled.
// Because it does not compete for a frontier slot, a user message continues the
// worker immediately even when all pool slots are busy (mirroring how the
// main-agent chat handler starts its run directly). The spawned goroutine owns one
// task-operation admission for the whole run and roots its context at ctx (pass the
// server root, never the HTTP request, so a disconnect cannot strand the run while
// task pause/delete/shutdown still stops it). Returns an error if the run could not
// be started; the intent is left untouched in that case.
func (e *Workers) RunDetachedIntent(ctx context.Context, t taskruntime.Handle, intentID int64, requestID, message, agentMessage string) error {
	info := t.Info()
	// Keep the existing task context as the execution parent: a short-lived
	// operation must not cancel the shared execution context when it finishes.
	var finish func()
	if e.Runs.Users != nil {
		var ok bool
		_, finish, ok = e.Runs.Users.Begin(ctx)
		if !ok {
			return fmt.Errorf("server is stopping")
		}
	} else {
		finish = func() {}
	}
	detached := false
	defer func() {
		if !detached {
			finish()
		}
	}()
	if !e.Runs.BeginTaskOperation(info.ID) {
		return fmt.Errorf("task is being deleted")
	}
	release := true
	defer func() {
		if release {
			e.Runs.EndTaskOperation(info.ID)
		}
	}()
	_, worker := e.Resolve(t)
	if worker == nil {
		return fmt.Errorf("worker 尚未就绪")
	}
	intent, err := e.Intents.ClaimPaused(info.ExplorationID, intentID)
	if err != nil {
		return err
	}
	// Record the human turn as a visible activity BEFORE the run starts, so it is
	// ordered ahead of any worker step and never appears without the run happening.
	// Keep the UI copy concise; ExecuteWithMessage writes the server-resolved
	// reference snapshot into the intent transcript as the LLM input.
	uid := intentID
	e.Events.Emit(info, dto.ActivityEvent{NodeID: &uid, Worker: "user", Kind: "user", Summary: message, Detail: message})
	release = false // ownership of the admission passes to the goroutine
	detached = true
	go func() {
		defer finish()
		defer e.Runs.EndTaskOperation(info.ID)
		e.runIntent(ctx, t, "chat", worker, intent, requestID, agentMessage)
	}()
	return nil
}

func taskExecutionPaused(cause error) bool {
	var abort *agent.AbortCause
	if !errors.As(cause, &abort) {
		return false
	}
	switch abort.Code {
	case "paused_by_user", "paused_by_orchestrator", "paused_on_reload", "paused_race_guard",
		"queued_for_admission", "llm_unavailable_queued", "task_deleted":
		return true
	default:
		return false
	}
}

func sleepCtx(ctx context.Context, d time.Duration) (done bool) {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}
