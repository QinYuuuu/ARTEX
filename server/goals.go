package server

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// bootstrapTask runs within the bootstrap operation reserved by admission.
// A pause or delete during round zero must not start the planner and workers.
func (s *TaskCoordinator) bootstrapTask(t taskruntime.Handle) {
	if t == nil {
		return
	}
	info := t.Info()
	ctx := s.runs.ExecContext(s.ctx, info.ID)
	if ctx.Err() != nil || s.reader.IsDeleting(info.ID) {
		return
	}
	s.events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "round",
		Summary: "第 0 轮目标拆解"})
	summaries := s.goals.Initialize(ctx, info)
	if ctx.Err() != nil || s.reader.IsDeleting(info.ID) {
		return
	}
	for _, summary := range summaries {
		s.events.Emit(info, dto.ActivityEvent{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.reader.IsDeleting(info.ID) {
		return
	}
	s.runner.Run(s.ctx, t)
}

// decomposeGoals borrows the task's live model chain and forwards its activity
// records unchanged. Only model execution counts as an active LLM call.
func (r *Runtime) decomposeGoals(ctx context.Context, info dto.TaskInfo) []dto.GoalInput {
	taskID, _ := strconv.ParseInt(info.ID, 10, 64)
	r.runs.BeginLLMCall(info.ID)
	defer r.runs.EndLLMCall(info.ID)
	goals := r.agents.AgentsForTask(info.ID).Goals
	specs := goals.Decompose(ctx, r.dir, info.Goal, info.Description, agent.NewBlackboard(info.ExplorationID), taskID, r.events.AgentEmitter(info))
	out := make([]dto.GoalInput, len(specs))
	for i, spec := range specs {
		out[i] = dto.GoalInput(spec)
	}
	return out
}
