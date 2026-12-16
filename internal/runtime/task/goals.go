package task

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
)

// decomposeGoals borrows the task's live model chain and forwards its activity
// records unchanged. Only model execution counts as an active LLM call.
func (r *agentCache) decomposeGoals(ctx context.Context, info dto.TaskInfo) []dto.GoalInput {
	taskID, _ := strconv.ParseInt(info.ID, 10, 64)
	runs := r.resources.Runs
	runs.BeginLLMCall(info.ID)
	defer runs.EndLLMCall(info.ID)
	goals := r.forTask(info.ID).Goals
	specs := goals.Decompose(ctx, r.dir, info.Goal, info.Description, agent.NewBlackboard(info.ExplorationID), taskID, r.resources.Events.AgentEmitter(info))
	out := make([]dto.GoalInput, len(specs))
	for i, spec := range specs {
		out[i] = dto.GoalInput(spec)
	}
	return out
}
