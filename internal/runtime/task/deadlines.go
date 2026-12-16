package task

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
)

// deadlines coordinates one absolute clock per task, including while paused.
// The planner callback is supplied by the execution loop when a timer starts.
type deadlines struct {
	Runs  *runState
	Store db.TaskStore

	settling     sync.Map // taskID -> bool, 任务已进入收尾时序(停止派/领新意图)
	deadline     sync.Map // taskID -> int64 unix, 绝对截止时刻(首次运行时盖章;0/缺省=不限)
	stamped      sync.Map // taskID -> bool, first_run_at 是否已盖章(本进程内只盖一次)
	coordStarted sync.Map // taskID -> bool, deadline 协调器是否已启动(Run/reload 去重)
}

// finalRound reports the verdict and whether a planner was available.
// Only an unavailable planner can be retried.
type finalRound func(context.Context, taskstate.Handle) (met, ready bool)

// 任务级超时协调器(见 docs/任务级超时与收尾设计.md §4/§8.5)。
// 绝对墙钟:每个带 timeout 的任务一个定时 goroutine,到点驱动有序收尾时序:
//   ① settling → ② worker 停领新意图 / ③ planner 丢弃普通 notify
//   ④ 等在跑 worker drain(受 grace) → ⑤ 终局一轮 planner 判定 → ⑥ 定终态(带守卫)

const (
	settleDrainGrace     = 90 * time.Second // 等在跑 worker 优雅收尾的上限;超过则硬 cancel
	deadlinePollInterval = 2 * time.Second  // deadline 未盖章/LLM 未就绪时的轮询间隔
	deadlineMaxSleep     = 30 * time.Second // 单次最长睡眠(便于周期复查终态)
)

// ---------- settling 状态 ----------

func (e *deadlines) IsSettling(taskID string) bool {
	v, _ := e.settling.Load(taskID)
	b, _ := v.(bool)
	return b
}

// markSettling flips settling on; returns true only for the first caller.
func (e *deadlines) markSettling(taskID string) bool {
	_, loaded := e.settling.LoadOrStore(taskID, true)
	return !loaded
}

// ---------- deadline ----------

// Deadline returns the task's absolute deadline (unix). Prefers the in-process
// map (stamped this session); falls back to the DB-loaded value (restart), seeding
// the map. 0 = no timeout / not yet stamped.
func (e *deadlines) Deadline(t taskstate.Handle) int64 {
	id := t.TaskID()
	if v, ok := e.deadline.Load(id); ok {
		return v.(int64)
	}
	deadlineAt := t.SnapshotLifecycle().DeadlineAt
	if deadlineAt > 0 {
		e.deadline.Store(id, deadlineAt)
		return deadlineAt
	}
	return 0
}

// Reset clears per-run state after deletion or after PostgreSQL has
// atomically committed timeout -> running and reset first_run_at/deadline_at. The
// configured TimeoutSeconds remains in TaskInfo, so the next real Planner/Worker run
// stamps a fresh full budget. coordStarted is reset because the coordinator that
// produced the timeout has already completed (or is in its final return path).
func (e *deadlines) Reset(taskID string) {
	e.settling.Delete(taskID)
	e.deadline.Delete(taskID)
	e.stamped.Delete(taskID)
	e.coordStarted.Delete(taskID)
}

// Stamp records first_run_at + deadline_at on the FIRST real run (LLM ready)
// of a timeout task, once per process. No-op when the task has no timeout.
func (e *deadlines) Stamp(t dto.TaskInfo) {
	if t.TimeoutSeconds <= 0 {
		return
	}
	if _, loaded := e.stamped.LoadOrStore(t.ID, true); loaded {
		return
	}
	dl, err := stampFirstRun(e.Runs.Index, e.Store, t.ID, t.TimeoutSeconds)
	if err != nil {
		log.Printf("[deadline] task %s 盖章 first_run 失败: %v", t.ID, err)
		e.stamped.Delete(t.ID) // 允许下次重试
		return
	}
	if dl > 0 {
		e.deadline.Store(t.ID, dl)
		log.Printf("[deadline] task %s 首次运行,截止于 %s", t.ID, time.Unix(dl, 0).Format("2006-01-02 15:04:05"))
	}
}

// ---------- 协调器 ----------

// Start launches the per-task deadline timer once (idempotent).
// Called from Run() and from the restart reload path, so non-active timeout tasks
// still get settled after their deadline even without live planner/worker loops.
func (e *deadlines) Start(ctx context.Context, t taskstate.Handle, final finalRound) {
	if t == nil || t.Info().TimeoutSeconds <= 0 {
		return
	}
	if rt, _ := e.Runs.reserve(ctx, t.TaskID(), &e.coordStarted, 1); rt != nil {
		rt.launch(func(ctx context.Context) { e.deadlineCoordinator(ctx, t, final) })
	}
}

// Started reports whether a coordinator was registered for this run.
func (e *deadlines) Started(id string) bool {
	_, ok := e.coordStarted.Load(id)
	return ok
}

// deadlineCoordinator waits until the task's absolute deadline, then runs the settle
// sequence. Absolute wall-clock: it keeps counting through pauses.
func (e *deadlines) deadlineCoordinator(ctx context.Context, t taskstate.Handle, final finalRound) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if dto.IsTaskTerminal(e.Runs.Index.LifecycleStatus(t.TaskID())) {
			return // already finished (goals met / failed) — nothing to time out
		}
		dl := e.Deadline(t)
		if dl <= 0 {
			if sleepCtx(ctx, deadlinePollInterval) { // not yet stamped (task hasn't really run)
				return
			}
			continue
		}
		if remaining := time.Until(time.Unix(dl, 0)); remaining > 0 {
			nap := remaining
			if nap > deadlineMaxSleep {
				nap = deadlineMaxSleep
			}
			if sleepCtx(ctx, nap) {
				return
			}
			continue
		}
		e.settleTask(ctx, t, final)
		return
	}
}

// settleTask runs the ordered settle sequence once (§4 steps ①–⑥).
func (e *deadlines) settleTask(ctx context.Context, t taskstate.Handle, final finalRound) {
	id := t.TaskID()
	if !e.markSettling(id) {
		return
	}
	log.Printf("[deadline] task %s 到达超时上限,进入收尾时序", id)

	// ④ 等在跑 worker/planner drain(在跑 run 因夹逼的 MaxDuration 自行进收尾);
	// 超过 grace 仍未清空 → 硬 cancel 该任务 exec ctx(settling-aware 分支正确归类)。
	hardStop := time.Now().Add(settleDrainGrace)
	for e.Runs.InflightCount(id) > 0 {
		if time.Now().After(hardStop) {
			log.Printf("[deadline] task %s drain 超时(%s),硬取消在跑 run", id, settleDrainGrace)
			e.Runs.CancelExec(id, apperrors.AbortSettleDrainTimeout)
			// Give workers a chance to persist their final state.
			if sleepCtx(ctx, 3*time.Second) {
				return
			}
			break
		}
		if sleepCtx(ctx, 500*time.Millisecond) {
			return // 引擎整体关停
		}
	}

	// ⑤ 终局一轮 planner(任务超时词,最后目标判定,不产新意图)。
	var met, ready bool
	for !ready {
		if !e.beginSettlement(ctx, id) {
			return
		}
		met, ready = final(ctx, t)
		e.Runs.EndTaskOperation(id)
		if !ready && (sleepCtx(ctx, deadlinePollInterval) || dto.IsTaskTerminal(e.Runs.Index.LifecycleStatus(id))) {
			return
		}
	}
	if !e.beginSettlement(ctx, id) {
		return
	}
	defer e.Runs.EndTaskOperation(id)

	// ⑥ 定终态(带守卫):met → done(completed);否则 timeout。若常规路径已先落 done,
	// 守卫(SetTaskStatusGuarded)会拒绝覆盖,保留 completed 语义。
	status := "timeout"
	if met {
		status = "done"
	}
	won, err := setStatusGuarded(e.Runs.Index, e.Store, id, status)
	switch {
	case err != nil:
		log.Printf("[deadline] task %s 落终态失败: %v", id, err)
	case won:
		log.Printf("[deadline] task %s 收尾完成,终态=%s", id, status)
	default:
		log.Printf("[deadline] task %s 收尾时已是终态,保留原状态", id)
	}
}

// A delete barrier can be rolled back. Wait outside the operation count so
// deletion can drain, then resume at the same step or exit on committed deletion.
func (e *deadlines) beginSettlement(ctx context.Context, id string) bool {
	for ctx.Err() == nil {
		if e.Runs.BeginTaskOperation(id) {
			return true
		}
		if sleepCtx(ctx, 500*time.Millisecond) {
			return false
		}
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) (done bool) {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}
