package db

import (
	"context"

	"github.com/uptrace/bun"
)

// ExplorationStore manages exploration roots, direct sources and finding transactions.
type ExplorationStore interface {
	Create(description, goal string) (int64, error)
	Root(expID int64) (description, goal string, err error)
	BumpRound(expID int64) (int64, error)
	RoundNo(expID int64) (int64, error)
	DirectSources(expID int64) ([]TaskSource, error)
	TaskID(expID int64) (int64, error)
	// Finding records and follow-ups.
	AddStandaloneFinding(taskID, nodeID int64, vulnclass, name, severity, summary, evidence, worker string, assetIDs []int64) (int64, error)
	RecordFinding(ctx context.Context, in RecordFindingInput) (out *RecordedFinding, err error)
	PopulateFindingTrafficIDs(nodes []*Node) error
	AddFindingFollowUpIntent(expID, findingID, findingNodeID int64, description string, audit Activity) (int64, Activity, error)
}

type explorationStore struct{ explorationSourceStore }

var _ ExplorationStore = (*explorationStore)(nil)

// NewExplorationStore borrows the shared pool across explorations.
func NewExplorationStore() ExplorationStore {
	return NewExplorationStoreWithDB(GetDB())
}

// NewExplorationStoreWithDB borrows the caller's database.
func NewExplorationStoreWithDB(d *DB) ExplorationStore {
	if d == nil {
		return nil
	}
	return &explorationStore{explorationSourceStore{db: d}}
}

// Create inserts an exploration root and returns its ID.
func (s *explorationStore) Create(description, goal string) (int64, error) {
	if err := postgresTextError(description, goal); err != nil {
		return 0, err
	}
	return insertExploration(context.Background(), s.db.Core.NewInsert(), description, goal)
}

func insertExploration(ctx context.Context, q *bun.InsertQuery, description, goal string) (int64, error) {
	values := map[string]any{"description": description, "goal": goal}
	var id int64
	err := q.Table("explorations").Model(&values).Returning("id").Scan(ctx, &id)
	return id, err
}

// Root returns the exploration's description and goal.
func (s *explorationStore) Root(expID int64) (description, goal string, err error) {
	err = s.db.Core.NewSelect().Table("explorations").Column("description", "goal").
		Where("id = ?", expID).Scan(context.Background(), &description, &goal)
	return
}

// BumpRound advances this exploration's planner-round counter and returns the
// new value (§2.3). Called once per planner wake-up.
func (s *explorationStore) BumpRound(expID int64) (int64, error) {
	var r int64
	err := s.db.Core.NewUpdate().Table("explorations").Set("round_no = round_no + 1").
		Where("id = ?", expID).Returning("round_no").Scan(context.Background(), &r)
	return r, err
}

// RoundNo returns the current planner-round counter.
func (s *explorationStore) RoundNo(expID int64) (int64, error) {
	var r int64
	err := s.db.Core.NewSelect().Table("explorations").Column("round_no").Where("id = ?", expID).Scan(context.Background(), &r)
	return r, err
}

// ExplorationDiag probes, at the moment of an activity FK violation (23503), why the
// parent row is unreachable. It reports whether the exploration row still exists, how
// many task rows reference it (a live task should keep exactly 1 — and RESTRICT on
// tasks.exploration_id means the exploration CANNOT be deleted while that row lives),
// and the current MAX(explorations.id). Together these tell apart the failure modes:
//   - expExists=false, taskRefs=0 → the whole row set is gone (DB reset / wrong DB).
//   - expExists=false, taskRefs=1 → impossible under RESTRICT; would mean a broken FK.
//   - expExists=true              → check which foreign key failed and whether the row was recreated.
func (d *DB) ExplorationDiag(expID int64) (expExists bool, taskRefs int, maxExpID int64, err error) {
	root := d.Core.NewSelect().Table("explorations").ColumnExpr("1").Where("id = ?", expID)
	refs := d.Core.NewSelect().Table("tasks").ColumnExpr("count(*)").Where("exploration_id = ?", expID)
	err = d.Core.NewSelect().Table("explorations").ColumnExpr("EXISTS (?)", root).
		ColumnExpr("(?)", refs).ColumnExpr("COALESCE(MAX(id),0)").Scan(context.Background(), &expExists, &taskRefs, &maxExpID)
	return
}
