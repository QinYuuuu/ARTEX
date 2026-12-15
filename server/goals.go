package server

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// startTaskEngine runs within the bootstrap operation reserved by admission.
// A pause or delete during round zero must not start the planner and workers.
func (s *TaskCoordinator) startTaskEngine(t taskruntime.Handle) {
	if t == nil {
		return
	}
	info := t.Info()
	ctx := s.engine.execContextFor(s.ctx, info.ID)
	if ctx.Err() != nil || s.engine.IsDeleting(info.ID) {
		return
	}
	s.engine.emitActivity(info, db.Activity{Worker: "planner", Kind: "round",
		Summary: "第 0 轮目标拆解"})
	summaries := s.goals.Initialize(ctx, info)
	if ctx.Err() != nil || s.engine.IsDeleting(info.ID) {
		return
	}
	for _, summary := range summaries {
		s.engine.emitActivity(info, db.Activity{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.engine.IsDeleting(info.ID) {
		return
	}
	s.engine.Run(s.ctx, t)
}

// decomposeGoals borrows the task's live model chain and forwards its activity
// records unchanged. Only model execution counts as an active LLM call.
func (r *Runtime) decomposeGoals(ctx context.Context, info dto.TaskInfo) []dto.GoalInput {
	taskID, _ := parseTaskID(info.ID)
	r.engine.BeginLLMCall(info.ID)
	defer r.engine.EndLLMCall(info.ID)
	goals := r.agents.AgentsForTask(info.ID).Goals
	specs := goals.Decompose(ctx, r.dir, info.Goal, info.Description, agent.NewBlackboard(info.ExplorationID), taskID, func(record db.Activity) {
		r.engine.emitActivity(info, record)
	})
	out := make([]dto.GoalInput, len(specs))
	for i, spec := range specs {
		out[i] = dto.GoalInput(spec)
	}
	return out
}
