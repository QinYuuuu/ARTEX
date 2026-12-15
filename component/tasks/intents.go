package tasks

import (
	"bytes"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

type intents struct {
	nodes db.ExplorationNodeStore
}

func NewIntents() component.TaskIntents {
	return &intents{nodes: db.NewExplorationNodeStore()}
}

func (s *intents) ResetRunningIntents(expID int64) (int64, error) {
	return s.nodes.ResetRunningIntents(expID)
}

func (s *intents) HasOpenGoal(expID int64) (bool, error) {
	return s.nodes.HasOpenGoal(expID)
}

func (s *intents) HasActiveIntent(expID int64) (bool, error) {
	return s.nodes.HasActiveIntent(expID)
}

func workerIntent(node *db.Node) *dto.WorkerIntent {
	return &dto.WorkerIntent{ID: node.ID, Payload: bytes.Clone(node.Payload)}
}

// ClaimNext preserves frontier order and the original best-effort scan.
// Only a successful conditional claim grants ownership to this worker.
func (s *intents) ClaimNext(expID int64, worker string) *dto.WorkerIntent {
	frontier, _ := s.nodes.Frontier(expID, 20)
	for _, node := range frontier {
		if claimed, _ := s.nodes.ClaimIntent(expID, node.ID, worker); claimed {
			return workerIntent(node)
		}
	}
	return nil
}

// ClaimPaused moves directly to running. Publishing an intermediate open
// state would allow a pool worker to race the detached run.
func (s *intents) ClaimPaused(expID, id int64) (*dto.WorkerIntent, error) {
	node, err := s.nodes.GetNode(expID, id)
	if err != nil {
		return nil, err
	}
	if node == nil || node.Kind != db.KindIntent {
		return nil, fmt.Errorf("intent not found")
	}
	if err := transitionPaused(s.nodes, expID, id, "running"); err != nil {
		return nil, err
	}
	return workerIntent(node), nil
}

func transitionPaused(nodes db.ExplorationNodeStore, expID, id int64, next string) error {
	changed, err := nodes.CompareAndSetIntentState(expID, id, "paused", next)
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("%w: 意图不再是 paused 状态", db.ErrIntentStateConflict)
	}
	return nil
}

func (s *intents) TransitionRunning(expID, id int64, next string) error {
	changed, err := s.nodes.CompareAndSetIntentState(expID, id, "running", next)
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("%w: 意图 %d 不再是 running 状态", db.ErrIntentStateConflict, id)
	}
	return nil
}

func (s *intents) BlockForQuota(expID, id int64) error {
	return s.nodes.SetIntentBlockedReason(expID, id, db.IntentBlockedLLMQuota)
}
