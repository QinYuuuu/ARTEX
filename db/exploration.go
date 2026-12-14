package db

import "context"

// ExplorationStore manages exploration roots, direct sources and finding transactions.
type ExplorationStore interface {
	ID() int64
	Root() (description, goal string, err error)
	BumpRound() (int64, error)
	RoundNo() (int64, error)

	DirectSources() ([]TaskSource, error)
	TaskID() (int64, error)

	// Finding records and follow-ups.
	AddStandaloneFinding(taskID, nodeID int64, vulnclass, name, severity, summary, evidence, worker string, assetIDs []int64) (int64, error)
	RecordFinding(ctx context.Context, in RecordFindingInput) (out *RecordedFinding, err error)
	PopulateFindingTrafficIDs(nodes []*Node) error
	AddFindingFollowUpIntent(findingID, findingNodeID int64, description string, audit Activity) (int64, Activity, error)
}

// Each store binds just the shared pool and the immutable exploration ID.
type explorationScope struct {
	db    *DB
	expID int64
}

type explorationStore struct{ explorationScope }

var _ ExplorationStore = (*explorationStore)(nil)

// NewExplorationStore scopes the initialized shared connection to an exploration.
func NewExplorationStore(id int64) ExplorationStore {
	return GetDB().Exploration(id)
}

// NewExplorationStoreWithDB binds an exploration ID without opening a pool or
// starting background work. The caller retains ownership of the database.
func NewExplorationStoreWithDB(d *DB, id int64) ExplorationStore {
	if d == nil {
		return nil
	}
	return &explorationStore{explorationScope{db: d, expID: id}}
}

// CreateExploration creates a new exploration root and returns its id.
func (d *DB) CreateExploration(description, goal string) (int64, error) {
	if err := postgresTextError(description, goal); err != nil {
		return 0, err
	}
	values := map[string]any{"description": description, "goal": goal}
	var id int64
	err := d.Core.NewInsert().Table("explorations").Model(&values).Returning("id").Scan(context.Background(), &id)
	return id, err
}

// Exploration returns a handle bound to an exploration id.
func (d *DB) Exploration(id int64) ExplorationStore { return NewExplorationStoreWithDB(d, id) }

func (s *explorationStore) ID() int64 { return s.expID }

// Root returns the exploration's description and goal.
func (s *explorationStore) Root() (description, goal string, err error) {
	err = s.db.Core.NewSelect().Table("explorations").Column("description", "goal").
		Where("id = ?", s.expID).Scan(context.Background(), &description, &goal)
	return
}

// BumpRound advances this exploration's planner-round counter and returns the
// new value (§2.3). Called once per planner wake-up.
func (s *explorationStore) BumpRound() (int64, error) {
	var r int64
	err := s.db.Core.NewUpdate().Table("explorations").Set("round_no = round_no + 1").
		Where("id = ?", s.expID).Returning("round_no").Scan(context.Background(), &r)
	return r, err
}

// RoundNo returns the current planner-round counter.
func (s *explorationStore) RoundNo() (int64, error) {
	var r int64
	err := s.db.Core.NewSelect().Table("explorations").Column("round_no").Where("id = ?", s.expID).Scan(context.Background(), &r)
	return r, err
}

// ExplorationDiag probes, at the moment of an activity FK violation (23503), why the
// parent row is unreachable. It reports whether the exploration row still exists, how
// many task rows reference it (a live task should keep exactly 1 — and RESTRICT on
// tasks.exploration_id means the exploration CANNOT be deleted while that row lives),
// and the current MAX(explorations.id). Together these tell apart the failure modes:
//   - expExists=false, taskRefs=0 → the whole row set is gone (DB reset / wrong DB).
//   - expExists=false, taskRefs=1 → impossible under RESTRICT; would mean a broken FK.
//   - expExists=true              → the write's expID is NOT this exploration (stale/
//     wrong id in the in-memory store); compare against Store.ID().
func (d *DB) ExplorationDiag(expID int64) (expExists bool, taskRefs int, maxExpID int64, err error) {
	root := d.Core.NewSelect().Table("explorations").ColumnExpr("1").Where("id = ?", expID)
	refs := d.Core.NewSelect().Table("tasks").ColumnExpr("count(*)").Where("exploration_id = ?", expID)
	err = d.Core.NewSelect().Table("explorations").ColumnExpr("EXISTS (?)", root).
		ColumnExpr("(?)", refs).ColumnExpr("COALESCE(MAX(id),0)").Scan(context.Background(), &expExists, &taskRefs, &maxExpID)
	return
}
