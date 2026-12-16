package task

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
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

// initializeGoals returns activity summaries in model order. The agent tool already
// persisted its results, so only the single original-goal fallback writes here.
func (s *scheduler) initializeGoals(info dto.TaskInfo, goals []dto.GoalInput) []string {
	var summaries []string
	for _, goal := range goals {
		if strings.TrimSpace(goal.Text) == "" {
			continue
		}
		summary := goal.Text
		if goal.VulnClass != "" {
			summary = fmt.Sprintf("[%s] %s", goal.VulnClass, goal.Text)
		}
		summaries = append(summaries, summary)
	}
	text := strings.TrimSpace(info.Goal)
	if len(summaries) != 0 || text == "" {
		return summaries
	}

	log.Printf("[goals] task %s: LLM 目标拆解无产出，回退为「原始目标作为单目标」", info.ID)
	// Legacy graphs may lack an origin. Keep both writes best effort and
	// report the original goal even if the graph could not be updated.
	origin, _ := s.Nodes.OriginFactID(info.ExplorationID)
	id, _ := s.Nodes.AddGoal(info.ExplorationID, map[string]any{"text": text}, "system")
	if origin > 0 && id > 0 {
		_ = s.Edges.Link(info.ExplorationID, origin, db.RelSpawns, id)
	}
	return []string{text}
}
