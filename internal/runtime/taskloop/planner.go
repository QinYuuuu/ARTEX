package taskloop

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Planner owns round numbering for both normal and final planning.
type Planner struct {
	*Resources
	Store  db.TaskStore
	rounds sync.Map // task ID -> *atomic.Int64
}

func (e *Planner) nextPlannerRound(id string) int64 {
	counter, _ := e.rounds.LoadOrStore(id, new(atomic.Int64))
	return counter.(*atomic.Int64).Add(1)
}

// Forget is called after all producers for this task have exited.
func (e *Planner) Forget(id string) { e.rounds.Delete(id) }

const plannerDebounce = 800 * time.Millisecond

// plannerHeartbeatInterval 解析任务的 planner 心跳间隔。TaskStore.CreateTaskWithOptions 已归一
// (低于 600 一律抬到 600);这里再兜一次底,防内存态异常值。
func plannerHeartbeatInterval(t dto.TaskInfo) time.Duration {
	sec := t.PlanHeartbeatSeconds
	if sec < dto.MinPlanHeartbeatSeconds { // 下限=默认=600(10min)
		sec = dto.MinPlanHeartbeatSeconds
	}
	return time.Duration(sec) * time.Second
}

// resetPlannerTimer 安全重臂一个可能已触发的 Timer(标准 Stop→drain→Reset 模式)。
func resetPlannerTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

func (e *Planner) Loop(ctx context.Context, t taskruntime.Handle) {
	info := t.Info()
	interval := plannerHeartbeatInterval(info)
	// 心跳定时器在 loop 入口臂 = 从任务 start 计时:即使是跳过首轮 planner 的 seed 任务
	// (Run 里 frontier 非空不 kick 首轮)、这里一直阻塞,心跳也会在「任务 start + interval」
	// 触发第一轮规划。之后每次唤醒(边沿/心跳)都重臂 = 距上次任意规划触发的时长。
	heartbeat := time.NewTimer(interval)
	defer heartbeat.Stop()

	// runRound 跑一轮规划(含 debounce 合并 + 各 guard)。src 仅用于日志区分触发来源。
	runRound := func(src string) {
		// debounce: coalesce a burst of changes into one planning round
		timer := time.NewTimer(plannerDebounce)
		defer timer.Stop()
	drain:
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.Wakeups():
			case <-timer.C:
				break drain
			}
		}
		planner, _ := e.Resolve(t)
		if planner == nil {
			return // idle until LLM configured
		}
		if e.Runs.IsPaused(info.ID) {
			return // user-paused: don't plan
		}
		if e.Runs.IsDeleting(info.ID) {
			return
		}
		// terminal task (goals all met → done, or failed): the run is over. A
		// resume/nudge — e.g. auto-resume of the active task on restart — must NOT
		// re-plan (it would burn an LLM round and re-confirm a settled result).
		if t.LifecycleState().Terminal {
			return
		}
		// 任务级超时收尾中:丢弃普通唤醒——worker 收尾写回、Resume 的 Notify 都不再
		// 触发常规规划轮;终局那一轮由协调器(settleTask)直接驱动,不走这里。
		if e.Deadlines.IsSettling(info.ID) {
			return
		}
		if !e.Runs.BeginTaskOperation(info.ID) {
			return
		}
		defer e.Runs.EndTaskOperation(info.ID)
		// goalless（人工直投）分支：任务已无 open 目标时 planner 不跑——跑了会重判
		// met→CancelExec 杀掉用户经主 agent 直投的意图。是否结束改由 frontier 决定：
		// 还有 open/running 意图 → 保持 running、静默等待；意图已全部跑干 → 落 done。
		// 整段纯 Go、不触发任何 LLM 调用，也不打规划轮 marker。
		if open, err := e.Intents.HasOpenGoal(info.ExplorationID); err == nil && !open {
			t.DrainTriggers() // 丢弃累积的 done/finding 触发，避免 goalless 长会话里无界增长
			if active, err := e.Intents.HasActiveIntent(info.ExplorationID); err == nil && !active {
				// frontier 抽干且无在跑意图 → 收尾。用 Guarded 版做 CAS，避免踩到并发的
				// pause/delete/超时收尾的状态转换。
				if won, err := taskruntime.SetStatusGuarded(e.Runs.Registry, e.Store, info.ID, "done"); err != nil {
					log.Printf("[goalless] task %s 收尾落 done 失败: %v", info.ID, err)
				} else if won {
					e.Events.Emit(info, dto.ActivityEvent{Worker: "system", Kind: "text",
						Summary: "目标已全部达成，直投意图已执行完毕，任务结束"})
				}
			}
			return // goalless 分支永不进入 planner.Plan
		}
		e.Deadlines.Stamp(info) // 首次真正规划 → 盖 first_run_at + 算 deadline(仅带 timeout 的任务)
		e.Events.Touch(info.ID)
		emit := e.Events.AgentEmitter(info)
		ectx := e.clockCtx(e.Runs.ExecContext(ctx, info.ID), t, false) // cancellable by Pause; 带任务 deadline
		if ectx.Err() != nil || e.Runs.IsDeleting(info.ID) {
			return
		}
		log.Printf("[planner] task %s 规划中…(%s 触发)", info.ID, src)
		// round marker: each Plan() is one planner round; emit a boundary so the
		// UI can separate rounds in the transcript (kind='round').
		e.Events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "round",
			Summary: fmt.Sprintf("第 %d 轮规划", e.nextPlannerRound(info.ID))})
		// what fired this round (worker done / finding; may be several — debounce
		// coalesces a burst; empty for time/heartbeat wakes).
		triggers := t.DrainTriggers()
		taskIDInt, _ := strconv.ParseInt(info.ID, 10, 64)
		e.Runs.BeginLLMCall(info.ID)
		met, reason, err := planner.Plan(ectx, taskIDInt, agent.NewBlackboard(info.ExplorationID), info.Goal, triggers, emit)
		e.Runs.EndLLMCall(info.ID)
		switch {
		case err != nil && ectx.Err() == nil:
			log.Printf("[planner] task %s 规划出错: %v", info.ID, err)
		case met:
			log.Printf("[planner] task %s 判定目标达成: %s", info.ID, reason)
			// 所有目标达成 → 持久化任务状态为 done（前端 DTO 会优先展示该终态）。
			if err := taskruntime.SetStatus(e.Runs.Registry, e.Store, info.ID, "done"); err != nil {
				log.Printf("[planner] task %s 标记完成落库失败: %v", info.ID, err)
			}
			// 任务已判完成 → 立刻取消在跑的 worker：它们手头的意图跑出来也没意义了。
			// 下一轮 worker 循环撞终态门就不再领新意图;被取消的这批走下方"任务已完成"分支
			// 归为 stopped(而非 blocked)。
			e.Runs.CancelExec(info.ID, agent.AbortGoalMet)
		default:
			log.Printf("[planner] task %s 规划完成", info.ID)
		}
		e.Events.Touch(info.ID)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.Wakeups():
			runRound("edge") // worker 结束 / finding / kill / resume / seed 首轮
		case <-heartbeat.C:
			// 周期兜底:死锁兜底 + 唤醒去监督飞行中的 worker(steer/kill) + 周期复查。
			runRound("heartbeat")
		}
		// 每次唤醒(边沿或心跳)后重臂心跳:任意规划触发都重算这段静置计时。
		resetPlannerTimer(heartbeat, interval)
	}
}

// FinalRound lets the coordinator retry readiness checks until a
// planner is available. Once a round runs, its verdict is final even on error.
func (e *Planner) FinalRound(ctx context.Context, t taskruntime.Handle) (met, ready bool) {
	info := t.Info()
	planner, _ := e.Resolve(t)
	if planner == nil {
		return false, false
	}
	// 独立 ctx(不挂 execCancel,避免 pause/硬 cancel 打断这最后一轮),带 Final 注入任务超时词。
	fctx := e.clockCtx(ctx, t, true)
	emit := e.Events.AgentEmitter(info)
	e.Events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "round",
		Summary: fmt.Sprintf("任务超时收尾·终局判定(第 %d 轮)", e.nextPlannerRound(info.ID))})
	tTaskID, _ := strconv.ParseInt(info.ID, 10, 64)
	e.Runs.BeginLLMCall(info.ID)
	met, reason, err := planner.Plan(fctx, tTaskID, agent.NewBlackboard(info.ExplorationID), info.Goal, t.DrainTriggers(), emit)
	e.Runs.EndLLMCall(info.ID)
	if err != nil {
		log.Printf("[deadline] task %s 终局规划出错: %v", info.ID, err)
	} else if met {
		log.Printf("[deadline] task %s 终局判定目标达成: %s", info.ID, reason)
	}
	return met, true
}
