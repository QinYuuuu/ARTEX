package tasks

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type taskGoals struct {
	decompose taskruntime.GoalDecomposer
	nodes     db.ExplorationNodeStore
	edges     db.ExplorationEdgeStore
}

func NewGoals(cfg *config.Config) (component.TaskGoals, error) {
	decompose, err := taskruntime.LookupGoalDecomposer(cfg)
	if err != nil {
		return nil, err
	}
	return &taskGoals{
		decompose: decompose,
		nodes:     db.NewExplorationNodeStore(),
		edges:     db.NewExplorationEdgeStore(),
	}, nil
}

// NeedsInitialization requires a successful query that found no goals.
// A failed lookup must not cause a second round of goal creation.
func (g *taskGoals) NeedsInitialization(explorationID int64) bool {
	goals, err := g.nodes.ListByKind(explorationID, db.KindGoal, 1)
	return err == nil && len(goals) == 0
}

// Initialize returns activity summaries in model order. The agent tool already
// persisted its results, so only the single original-goal fallback writes here.
func (g *taskGoals) Initialize(ctx context.Context, info dto.TaskInfo) []string {
	var summaries []string
	for _, goal := range g.decompose(ctx, info) {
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
