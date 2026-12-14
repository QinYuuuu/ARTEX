package agent

import "github.com/Autumn-27/artex/db"

// Blackboard fixes the exploration ID for a run. Source reads reuse the
// stateless stores with the source's ID.
type Blackboard struct {
	id           int64
	explorations db.ExplorationStore
	nodes        db.ExplorationNodeStore
	edges        db.ExplorationEdgeStore
	anchors      db.ExplorationAnchorStore
	activity     db.ExplorationActivityStore
	constraints  db.TaskConstraintStore
}

// NewBlackboard binds a run to the initialized shared pool.
func NewBlackboard(id int64) *Blackboard {
	return newBlackboard(db.GetDB(), id)
}

func newBlackboard(pg *db.DB, id int64) *Blackboard {
	if pg == nil {
		return nil
	}
	return &Blackboard{
		id:           id,
		explorations: db.NewExplorationStoreWithDB(pg),
		nodes:        db.NewExplorationNodeStoreWithDB(pg),
		edges:        db.NewExplorationEdgeStoreWithDB(pg),
		anchors:      db.NewExplorationAnchorStoreWithDB(pg),
		activity:     db.NewExplorationActivityStoreWithDB(pg),
		constraints:  db.NewTaskConstraintStoreWithDB(pg),
	}
}

func (b Blackboard) source(id int64) *Blackboard {
	b.id = id
	return &b
}
