package server

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	settingscomponent "github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type goalSpec struct {
	Text      string
	VulnClass string
}

// resumeAdmissionMode preserves the original first-run mode across repeated
// admissions. Legacy queued rows have no queue_mode, so their graph decides.
func (s *TaskCoordinator) resumeAdmissionMode(t taskruntime.Handle) string {
	if t == nil {
		return "resume"
	}
	lifecycle := t.SnapshotLifecycle()
	if lifecycle.QueueMode == "bootstrap" {
		return "bootstrap"
	}
	if lifecycle.FirstRunAt == 0 {
		goals, err := db.NewExplorationNodeStoreWithDB(s.pg).ListByKind(t.Info().ExplorationID, db.KindGoal, 1)
		if err == nil && len(goals) == 0 {
			return "bootstrap"
		}
	}
	return "resume"
}

func (s *TaskCoordinator) startTaskEngine(t taskruntime.Handle) {
	info := t.Info()
	ctx := s.engine.execContextFor(s.ctx, info.ID)
	if ctx.Err() != nil || s.engine.IsDeleting(info.ID) {
		return
	}
	s.engine.emitActivity(info, db.Activity{Worker: "planner", Kind: "round",
		Summary: "第 0 轮目标拆解"})
	goals := s.createGoals(ctx, t, func(r db.Activity) {
		s.engine.emitActivity(info, r)
	})
	if ctx.Err() != nil || s.engine.IsDeleting(info.ID) {
		return
	}
	for _, g := range goals {
		summary := g.Text
		if g.VulnClass != "" {
			summary = fmt.Sprintf("[%s] %s", g.VulnClass, g.Text)
		}
		s.engine.emitActivity(info, db.Activity{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.engine.IsDeleting(info.ID) {
		return
	}
	s.engine.Run(s.ctx, t)
}

func (s *TaskCoordinator) occupiesConcurrencySlot(t taskruntime.Handle) bool {
	if t == nil {
		return false
	}
	id := t.TaskID()
	lifecycle := t.LifecycleState()
	if lifecycle.Queued || lifecycle.Paused || lifecycle.Terminal {
		return false
	}
	// Deletion temporarily pauses the Engine but has not committed yet. Preserve
	// the task's slot until PostgreSQL deletion succeeds; otherwise FIFO promotion
	// during the drain window could over-admit if deletion later aborts and the
	// persisted running task is restored.
	if s.engine.IsDeleting(id) {
		return true
	}
	return !s.engine.IsPaused(id) && (s.engine.ReadyForTask(t) || s.engine.ActiveLLMCalls(id) > 0)
}

func (s *TaskCoordinator) runningTaskCount(excludeID string) int {
	count := 0
	for _, task := range s.taskRegistry().Ordered() {
		if task.TaskID() != excludeID && s.occupiesConcurrencySlot(task) {
			count++
		}
	}
	return count
}

// admitTask is the single admission path for new, resumed, rerun and follow-up
// work. It atomically either starts the task or appends it to the persistent FIFO
// queue. mode is bootstrap for a freshly-created task and resume otherwise.
func (s *TaskCoordinator) admitTask(t taskruntime.Handle, mode string) (queued bool, err error) {
	return s.admitTaskWhen(t, mode, false)
}

// admitPausedTask is the task-control resume path. The paused precondition is
// checked under the same scheduler lock as admission so a concurrent pause,
// dequeue or FIFO promotion cannot leave database and Engine state divergent.
func (s *TaskCoordinator) admitPausedTask(t taskruntime.Handle) (queued bool, err error) {
	return s.admitTaskWhen(t, "resume", true)
}

func (s *TaskCoordinator) admitTaskWhen(t taskruntime.Handle, mode string, requirePaused bool) (queued bool, err error) {
	if t == nil {
		return false, fmt.Errorf("task not found")
	}
	id := t.TaskID()
	if mode != "bootstrap" {
		mode = "resume"
	}
	s.concMu.Lock()
	defer s.concMu.Unlock()
	// Delete installs its barrier under concMu as well. Re-resolve after acquiring
	// the lock so a request that captured a task pointer before successful deletion
	// cannot revive that stale handle after StopTask clears its Engine maps.
	current, exists := s.taskRegistry().LookupExact(id)
	if !exists || current != t || s.engine.IsDeleting(id) {
		return false, fmt.Errorf("task is being deleted")
	}
	if !s.engine.beginTaskOperation(id) {
		return false, fmt.Errorf("task is being deleted")
	}
	defer s.engine.decInflight(id)
	lifecycle := t.SnapshotLifecycle()
	if requirePaused {
		if dto.IsTaskTerminal(lifecycle.Status) {
			return false, fmt.Errorf("终态任务不能执行继续")
		}
		if !lifecycle.Paused {
			return false, fmt.Errorf("仅已暂停的任务可以继续")
		}
		mode = s.resumeAdmissionMode(t)
	}
	wasTerminal := dto.IsTaskTerminal(lifecycle.Status)
	wasPaused := lifecycle.Paused || s.engine.IsPaused(id)
	wasQueued := lifecycle.Queued
	engineWasPaused := s.engine.IsPaused(id)
	enabled, limit := settingscomponent.New(s.runtimeConfig).ConcurrencyLimit()
	ready := s.engine.ReadyForTask(t)

	// Work added to a task that is already admitted only needs a wake-up. This
	// matters when the configured limit was lowered below the current running
	// count: an existing task must not suddenly mark itself queued while its
	// planner/workers are still live. Still compare-and-commit the persisted
	// status: a concurrent terminal transition must win instead of being silently
	// reported as a successful follow-up admission.
	if !wasTerminal && !wasPaused && !wasQueued && s.engine.Started(id) && (!enabled || ready) {
		if err := taskruntime.ApplyAdmission(s.taskRegistry(), s.taskStorage(), id, lifecycle.Status, lifecycle.Status, false, "resume", false); err != nil {
			return false, err
		}
		s.startAdmittedTask(t, "resume")
		return false, nil
	}

	// Preserve the original first-run mode across repeated admissions. Legacy
	// queued rows have an empty queue_mode, so infer bootstrap from their graph.
	if wasQueued {
		switch lifecycle.QueueMode {
		case "bootstrap":
			mode = "bootstrap"
		case "":
			mode = s.resumeAdmissionMode(t)
		}
	}

	readyBacklog := enabled && s.hasReadyQueuedTask(id)
	atCapacity := enabled && s.runningTaskCount(id) >= limit
	shouldQueue := enabled && (!ready || readyBacklog || atCapacity)

	// Install the execution barrier before reviving a terminal/paused task. Without
	// this ordering, its already-running worker loops can claim the newly-opened
	// intent in the gap between status=running and queued=true.
	if shouldQueue || wasTerminal || wasPaused || wasQueued {
		s.engine.Pause(id, agent.Causef("queued_for_admission", "任务等待运行准入",
			"任务正在等待并发队列或准入状态提交，本次执行已停止；只有获得运行槽后才会重新领取意图"))
	}

	status := lifecycle.Status
	if wasTerminal {
		status = "running"
	}
	if err := taskruntime.ApplyAdmission(s.taskRegistry(), s.taskStorage(), id, lifecycle.Status, status, shouldQueue, mode, wasQueued); err != nil {
		if !engineWasPaused && !wasPaused && !wasQueued {
			s.engine.Resume(t)
		}
		return false, err
	}
	if lifecycle.Status == "timeout" && status == "running" {
		// ApplyTaskAdmission reset this timed-out run's persisted clock. Clear the
		// matching Engine gates before either parking it in FIFO or starting work;
		// otherwise the old settling flag would make every worker skip forever.
		s.engine.resetTimeoutRevival(id)
	}
	if shouldQueue {
		if !wasQueued {
			summary := fmt.Sprintf("已排队：达到并发上限 %d，等待空位后自动开始", limit)
			switch {
			case !ready:
				summary = "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始"
			case readyBacklog:
				summary = "已排队：已有更早的任务等待运行，将按 FIFO 顺序自动开始"
			}
			s.engine.emitActivity(t.Info(), db.Activity{Worker: "system", Kind: "text", Summary: summary})
		}
		return true, nil
	}
	s.startAdmittedTask(t, mode)
	return false, nil
}

func (s *TaskCoordinator) hasReadyQueuedTask(excludeID string) bool {
	for _, task := range s.taskRegistry().Ordered() {
		lifecycle := task.LifecycleState()
		if task.TaskID() != excludeID && lifecycle.Queued && !lifecycle.Paused && !lifecycle.Terminal && s.engine.ReadyForTask(task) {
			return true
		}
	}
	return false
}

func (s *TaskCoordinator) startAdmittedTask(t taskruntime.Handle, mode string) {
	id := t.TaskID()
	if mode == "bootstrap" {
		_, finish, ok := s.life.users.Begin(s.ctx)
		if !ok {
			return
		}
		if !s.engine.beginTaskOperation(id) {
			finish()
			return
		}
		// A first-run task may have kept the Engine pause barrier while waiting
		// in the concurrency queue. Clear it only after operation admission, or
		// startTaskEngine's first execContextFor call would return a cancelled
		// context and silently strand the dequeued task.
		if s.engine.IsPaused(id) {
			s.engine.Resume(t)
		}
		go func() {
			defer finish()
			defer s.engine.decInflight(id)
			s.startTaskEngine(t)
		}()
		return
	}
	s.engine.Run(s.ctx, t)
	s.engine.Resume(t)
	// Run returns early for an already-started task. Explicitly ensure a timeout
	// coordinator exists after resume; resetTimeoutRevival cleared the completed
	// coordinator's marker and the next real call will stamp a fresh deadline.
	s.engine.startDeadlineCoordinator(s.ctx, t)
}

func (s *TaskCoordinator) reconcileConcurrency() {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	enabled, limit := settingscomponent.New(s.runtimeConfig).ConcurrencyLimit()

	// A task whose provider chain becomes unavailable cannot do useful work and
	// must not reserve a limited running slot forever. Park it persistently so a
	// later profile edit/recovery can re-enter through the same FIFO path.
	if enabled {
		for _, task := range s.taskRegistry().Ordered() {
			id := task.TaskID()
			lifecycle := task.LifecycleState()
			if lifecycle.Queued || lifecycle.Paused || s.engine.IsPaused(id) || s.engine.IsDeleting(id) ||
				lifecycle.Terminal || s.engine.ReadyForTask(task) || s.engine.ActiveLLMCalls(id) > 0 {
				continue
			}
			mode := s.resumeAdmissionMode(task)
			s.engine.Pause(id, agent.Causef("llm_unavailable_queued", "LLM 不可用，任务进入等待队列",
				"任务当前无法解析可运行的 Planner/Worker LLM，已释放并发槽；配置恢复后按队列顺序继续"))
			if err := taskruntime.Enqueue(s.taskRegistry(), s.taskStorage(), id, mode); err != nil {
				s.engine.Resume(task)
				log.Printf("[concurrency] task %s 因 LLM 不可用入队失败: %v", id, err)
				continue
			}
			s.engine.emitActivity(task.Info(), db.Activity{Worker: "system", Kind: "text",
				Summary: "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始"})
		}
	}

	type queuedTask struct {
		task      taskruntime.Handle
		lifecycle taskruntime.LifecycleSnapshot
	}
	queued := []queuedTask{}
	for _, task := range s.taskRegistry().Ordered() {
		lifecycle := task.SnapshotLifecycle()
		if lifecycle.Queued && !dto.IsTaskTerminal(lifecycle.Status) {
			queued = append(queued, queuedTask{task: task, lifecycle: lifecycle})
		}
	}
	sort.SliceStable(queued, func(i, j int) bool {
		left, right := queued[i].lifecycle.QueuedAt, queued[j].lifecycle.QueuedAt
		if left == 0 {
			left = queued[i].task.Info().CreatedAt * int64(1e9)
		}
		if right == 0 {
			right = queued[j].task.Info().CreatedAt * int64(1e9)
		}
		if left != right {
			return left < right
		}
		// Old rows may not have queued_at and task creation timestamps are only
		// kept to second precision in memory. Task ids are monotonic, providing a
		// deterministic oldest-first fallback for those ties.
		leftID, leftErr := strconv.ParseInt(queued[i].task.TaskID(), 10, 64)
		rightID, rightErr := strconv.ParseInt(queued[j].task.TaskID(), 10, 64)
		if leftErr == nil && rightErr == nil {
			return leftID < rightID
		}
		return queued[i].task.TaskID() < queued[j].task.TaskID()
	})
	slots := len(queued)
	if enabled {
		slots = limit - s.runningTaskCount("")
	}
	for _, entry := range queued {
		if slots <= 0 {
			break
		}
		task := entry.task
		lifecycle := task.SnapshotLifecycle()
		// Keep FIFO order, but do not consume a concurrency slot for a task
		// whose explicit chain/global provider is unavailable. It will be retried
		// after the user configures or resets its LLM chain.
		if lifecycle.Paused || (enabled && !s.engine.ReadyForTask(task)) {
			continue
		}
		mode := lifecycle.QueueMode
		if mode != "bootstrap" && mode != "resume" {
			mode = s.resumeAdmissionMode(task)
		}
		if mode != "bootstrap" {
			mode = "resume"
		}
		id := task.TaskID()
		if !s.engine.beginTaskOperation(id) {
			continue
		}
		if err := taskruntime.ApplyAdmission(s.taskRegistry(), s.taskStorage(), id, lifecycle.Status, lifecycle.Status, false, mode, false); err != nil {
			s.engine.decInflight(id)
			continue
		}
		s.startAdmittedTask(task, mode)
		s.engine.decInflight(id)
		slots--
	}
}

// reviveTask 让一个已停下的任务重新跑起来:把终态(done/failed/timeout)拉回 running、
// 解除暂停,并(重)启动引擎循环 + 唤醒。已在 running 且未暂停的任务:只剩 Run 里的一次
// Notify,近乎无副作用。用于「主 agent set_goals 新增目标」和「重跑 blocked 意图」两处。
//
// 为什么必须显式复活:planner/worker 循环的终态门(engine.go)会吞掉普通 notify——光改
// 图 + Notify 唤不醒已判完成的任务;重启后终态任务的 goroutine 也可能已不在,故还要 Run。
func (s *TaskCoordinator) reviveTask(t taskruntime.Handle) {
	if t == nil {
		return
	}
	s.taskAdmission().Revive(t)
}

// createGoals materializes the goal node(s) under the task root (rel objective).
// Decomposition is done ENTIRELY by the LLM (the project requires an LLM). There is
// no rule-based fallback splitter — it only ever produced garbage (shredded URLs,
// meaningless 2-way splits). If the LLM yields nothing (an error), the raw task goal
// is used verbatim as a single goal so the task still has something to judge against.
// Returns the seeded specs so callers can emit activity records for them.
// emit, when non-nil, is forwarded to DecomposeGoals so LLM steps are visible in the UI.
func (s *TaskCoordinator) createGoals(ctx context.Context, t taskruntime.Handle, emit func(db.Activity)) []goalSpec {
	if t == nil {
		return nil
	}
	// Use the SAME LLM the task runs on (its pinned profile, else the active profile),
	// NOT llmclient.FromEnv() — the LLM is configured via the UI (DB profile), not env vars,
	// so FromEnv returned empty and every task silently fell back to the crude rule
	// splitter (which shredded URLs / made meaningless 2-way splits).
	var specs []goalSpec
	info := t.Info()
	store := db.NewExplorationNodeStoreWithDB(s.pg)
	taskID, _ := strconv.ParseInt(info.ID, 10, 64)
	s.engine.BeginLLMCall(info.ID)
	goalRuntime := s.agents.AgentsForTask(info.ID).Goals
	decomposed := goalRuntime.Decompose(ctx, s.dir, info.Goal, info.Description, s.engine.assets, agent.NewBlackboard(info.ExplorationID), taskID, emit)
	s.engine.EndLLMCall(info.ID)
	for _, g := range decomposed {
		if strings.TrimSpace(g.Text) != "" {
			specs = append(specs, goalSpec{Text: g.Text, VulnClass: g.VulnClass})
		}
	}
	if len(specs) == 0 {
		// No decomposed goals (LLM error / no provider): use the raw task goal verbatim
		// as a single goal so the task still has something to judge against. This is the
		// only path that writes here — decomposed goals are already persisted by the tool.
		if g := strings.TrimSpace(info.Goal); g != "" {
			log.Printf("[goals] task %s: LLM 目标拆解无产出，回退为「原始目标作为单目标」", info.ID)
			origin, _ := store.OriginFactID(info.ExplorationID)
			id, _ := store.AddNode(info.ExplorationID, db.KindGoal, map[string]any{"text": g}, 0, "open", "system", nil)
			if origin > 0 && id > 0 {
				_ = db.NewExplorationEdgeStoreWithDB(s.pg).Link(info.ExplorationID, origin, db.RelSpawns, id) // goal descends from the task root (origin fact)
			}
			specs = []goalSpec{{Text: g}}
		}
	}
	return specs
}
