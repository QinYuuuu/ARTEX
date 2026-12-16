package tasks

import (
	"fmt"
	"log"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

type taskGoals struct {
	nodes db.ExplorationNodeStore
	edges db.ExplorationEdgeStore
}

func NewGoals() component.TaskGoals {
	return &taskGoals{
		nodes: db.NewExplorationNodeStore(),
		edges: db.NewExplorationEdgeStore(),
	}
}

// Initialize returns activity summaries in model order. The agent tool already
// persisted its results, so only the single original-goal fallback writes here.
func (g *taskGoals) Initialize(info dto.TaskInfo, goals []dto.GoalInput) []string {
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
	origin, _ := g.nodes.OriginFactID(info.ExplorationID)
	id, _ := g.nodes.AddGoal(info.ExplorationID, map[string]any{"text": text}, "system")
	if origin > 0 && id > 0 {
		_ = g.edges.Link(info.ExplorationID, origin, db.RelSpawns, id)
	}
	return []string{text}
}
