package agent

import "github.com/Autumn-27/artex/db"

// blackboardStores is the subset of the shared pool used by agent runs.
type blackboardStores interface {
	Exploration(int64) db.ExplorationStore
	ExplorationNodes(int64) db.ExplorationNodeStore
	ExplorationEdges(int64) db.ExplorationEdgeStore
	ExplorationAnchors(int64) db.ExplorationAnchorStore
	ExplorationActivities(int64) db.ExplorationActivityStore
	TaskConstraints(int64) db.TaskConstraintStore
}

// Blackboard fixes the exploration ID for a run. Source reads use the same pool
// with their own ID and never change the caller's scope.
type Blackboard struct {
	stores blackboardStores
	id     int64
}

// NewBlackboard binds a run to the initialized shared pool.
func NewBlackboard(id int64) *Blackboard {
	pg := db.GetDB()
	if pg == nil {
		return nil
	}
	return &Blackboard{stores: pg, id: id}
}

func (b *Blackboard) source(id int64) *Blackboard {
	return &Blackboard{stores: b.stores, id: id}
}

func (b *Blackboard) root() db.ExplorationStore          { return b.stores.Exploration(b.id) }
func (b *Blackboard) nodes() db.ExplorationNodeStore     { return b.stores.ExplorationNodes(b.id) }
func (b *Blackboard) edges() db.ExplorationEdgeStore     { return b.stores.ExplorationEdges(b.id) }
func (b *Blackboard) anchors() db.ExplorationAnchorStore { return b.stores.ExplorationAnchors(b.id) }
func (b *Blackboard) activity() db.ExplorationActivityStore {
	return b.stores.ExplorationActivities(b.id)
}
func (b *Blackboard) constraints() db.TaskConstraintStore {
	if b == nil {
		return nil
	}
	return b.stores.TaskConstraints(b.id)
}
