package task

import (
	"bytes"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

func workerIntent(node *db.Node) *dto.WorkerIntent {
	return &dto.WorkerIntent{ID: node.ID, Payload: bytes.Clone(node.Payload)}
}

// claimNext preserves frontier order and the original best-effort scan.
// Only a successful conditional claim grants ownership to this worker.
func (s *loopResources) claimNext(expID int64, worker string) *dto.WorkerIntent {
	frontier, _ := s.Nodes.Frontier(expID, 20)
	for _, node := range frontier {
		if claimed, _ := s.Nodes.ClaimIntent(expID, node.ID, worker); claimed {
			return workerIntent(node)
		}
	}
	return nil
}

// claimPaused moves directly to running. Publishing an intermediate open
// state would allow a pool worker to race the detached run.
func (s *loopResources) claimPaused(expID, id int64) (*dto.WorkerIntent, error) {
	node, err := s.Nodes.GetNode(expID, id)
	if err != nil {
		return nil, err
	}
	if node == nil || node.Kind != db.KindIntent {
		return nil, fmt.Errorf("intent not found")
	}
	changed, err := s.Nodes.CompareAndSetIntentState(expID, id, "paused", "running")
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, fmt.Errorf("%w: 意图不再是 paused 状态", db.ErrIntentStateConflict)
	}
	return workerIntent(node), nil
}

func (s *loopResources) transitionRunning(expID, id int64, next string) error {
	changed, err := s.Nodes.CompareAndSetIntentState(expID, id, "running", next)
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("%w: 意图 %d 不再是 running 状态", db.ErrIntentStateConflict, id)
	}
	return nil
}

func (s *loopResources) blockForQuota(expID, id int64) error {
	return s.Nodes.SetIntentBlockedReason(expID, id, db.IntentBlockedLLMQuota)
}
