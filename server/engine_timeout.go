package server

import (
	"context"
	"fmt"
	"log"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// clockCtx layers the task's TaskClock (absolute deadline) onto a run's context so
// worker/planner can clamp their wall-clock budget and pick per-run vs task-timeout
// wrap-up words. final marks the coordinator-driven terminal planner round.
func (e *Engine) clockCtx(base context.Context, t taskruntime.Handle, final bool) context.Context {
	dl := e.timeouts.Deadline(t)
	if dl <= 0 && !final {
		return base // no timeout → unchanged behavior
	}
	return agent.WithTaskClock(base, agent.TaskClock{DeadlineUnix: dl, Final: final})
}

func (e *Engine) startDeadlineCoordinator(ctx context.Context, t taskruntime.Handle) {
	e.timeouts.Start(ctx, t, e.runFinalPlannerRound)
}

// runFinalPlannerRound lets the coordinator retry readiness checks until a
// planner is available. Once a round runs, its verdict is final even on error.
func (e *Engine) runFinalPlannerRound(ctx context.Context, t taskruntime.Handle) (met, ready bool) {
	info := t.Info()
	planner, _ := e.snapshotFor(t)
	if planner == nil {
		return false, false
	}
	// 独立 ctx(不挂 execCancel,避免 pause/硬 cancel 打断这最后一轮),带 Final 注入任务超时词。
	fctx := e.clockCtx(ctx, t, true)
	emit := e.events.AgentEmitter(info)
	e.events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "round",
		Summary: fmt.Sprintf("任务超时收尾·终局判定(第 %d 轮)", e.nextPlannerRound(info.ID))})
	tTaskID, _ := strconv.ParseInt(info.ID, 10, 64)
	e.BeginLLMCall(info.ID)
	met, reason, err := planner.Plan(fctx, tTaskID, agent.NewBlackboard(info.ExplorationID), info.Goal, t.DrainTriggers(), emit)
	e.EndLLMCall(info.ID)
	if err != nil {
		log.Printf("[deadline] task %s 终局规划出错: %v", info.ID, err)
	} else if met {
		log.Printf("[deadline] task %s 终局判定目标达成: %s", info.ID, reason)
	}
	return met, true
}
