package llm

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
)

// DecomposeGoals borrows the task's live model chain and forwards its activity
// records unchanged. Only model execution counts as an active LLM call.
func (r *TaskExecution) DecomposeGoals(ctx context.Context, info dto.TaskInfo) []dto.GoalInput {
	taskID, _ := strconv.ParseInt(info.ID, 10, 64)
	r.Engine.BeginLLMCall(info.ID)
	defer r.Engine.EndLLMCall(info.ID)
	goals := r.AgentsForTask(info.ID).Goals
	specs := goals.Decompose(ctx, r.Dir, info.Goal, info.Description, agent.NewBlackboard(info.ExplorationID), taskID, r.Events.AgentEmitter(info))
	out := make([]dto.GoalInput, len(specs))
	for i, spec := range specs {
		out[i] = dto.GoalInput(spec)
	}
	return out
}
