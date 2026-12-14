package db

import (
	"context"

	"github.com/uptrace/bun"
)

// ExplorationEdgeStore manages exploration_edges and queries graph relationships.
type ExplorationEdgeStore interface {
	FindingIntentsWithSources(expID int64) (map[int64]int64, error)

	Link(expID, from int64, rel string, to int64) error
	Edges(expID int64, limit int) ([]Edge, error)
	EdgesTouching(expID int64, ids []int64) ([]Edge, error)
	FactsYielded(expID, intentID int64) ([]int64, error)
	FindingLineage(expID, nodeID int64) ([]*Node, []Edge, error)
	FindingIntents(expID int64) (map[int64]int64, error)
	FindingIntentsTerminal(expID int64) (map[int64]int64, error)
	CoveredMembers(expID int64) (map[int64]int64, error)
	DigestMembers(expID, digestID int64) ([]int64, error)
}

type explorationEdgeStore struct{ explorationSourceStore }

// NewExplorationEdgeStore uses the initialized shared pool.
func NewExplorationEdgeStore() ExplorationEdgeStore {
	return NewExplorationEdgeStoreWithDB(GetDB())
}

// NewExplorationEdgeStoreWithDB borrows the caller's database.
func NewExplorationEdgeStoreWithDB(d *DB) ExplorationEdgeStore {
	if d == nil {
		return nil
	}
	return &explorationEdgeStore{explorationSourceStore{db: d}}
}

// Exploration edge relations (exploration_edges.rel).
const (
	RelSpawns      = "spawns"
	RelDerivedFrom = "derived_from"
	RelYields      = "yields"
	RelProves      = "proves"
	RelCovers      = "covers" // digest --covers--> member (cold-digest-spec §1); source of truth for "which digest folds node X"
)

// Edge is one row from exploration_edges.
type Edge struct {
	From int64 `bun:"src_id"`
	Rel  string
	To   int64 `bun:"dst_id"`
}

// Link adds a typed exploration edge (idempotent).
func (s *explorationEdgeStore) Link(expID, from int64, rel string, to int64) error {
	q := s.db.Core.NewInsert().On("CONFLICT (exploration_id, src_id, rel, dst_id) DO NOTHING")
	return insertExplorationEdge(context.Background(), q, expID, from, rel, to)
}

// Link and digest coverage are idempotent. Finding creation passes an insert
// without conflict handling so that duplicate lineage aborts the transaction.
func insertExplorationEdge(ctx context.Context, q *bun.InsertQuery, expID, from int64, rel string, to int64) error {
	if err := postgresTextError(rel); err != nil {
		return err
	}
	values := map[string]any{"exploration_id": expID, "src_id": from, "rel": rel, "dst_id": to}
	_, err := q.Table("exploration_edges").Model(&values).Exec(ctx)
	return err
}

func explorationEdges(core bun.IDB, expID int64) *bun.SelectQuery {
	return core.NewSelect().Table("exploration_edges").Where("exploration_id = ?", expID)
}

func readEdges(ctx context.Context, q *bun.SelectQuery) ([]Edge, error) {
	var edges []Edge
	if err := q.Column("src_id", "rel", "dst_id").Scan(ctx, &edges); err != nil {
		return nil, err
	}
	return edges, nil
}

// EdgesTouching returns every edge with one end among ids — the 播报板 uses it to
// spell out where a node came from and what it produced.
func (s *explorationEdgeStore) EdgesTouching(expID int64, ids []int64) ([]Edge, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q := explorationEdges(s.db.Core, expID).Where("src_id IN (?0) OR dst_id IN (?0)", bun.In(ids))
	return readEdges(context.Background(), q)
}

// Edges lists exploration edges (for graph viz).
func (s *explorationEdgeStore) Edges(expID int64, limit int) ([]Edge, error) {
	if limit <= 0 {
		limit = 5000
	}
	return readEdges(context.Background(), explorationEdges(s.db.Core, expID).Limit(limit))
}

func (s *explorationEdgeStore) yields(expID int64, kind string) *bun.SelectQuery {
	return s.db.Core.NewSelect().TableExpr("exploration_edges AS e").
		Join("JOIN exploration_nodes AS n ON n.id = e.dst_id AND n.exploration_id = e.exploration_id").
		Where("e.exploration_id = ?", expID).Where("e.rel = ?", RelYields).Where("n.kind = ?", kind)
}

// FactsYielded returns the ids of fact nodes an intent produced (intent --yields-->
// fact), oldest first. Used to spell out the round's incremental facts to the planner
// alongside the finished worker's output. Best-effort: returns nil for an intent with
// no facts (or a missing one).
func (s *explorationEdgeStore) FactsYielded(expID, intentID int64) ([]int64, error) {
	var ids []int64
	err := s.yields(expID, KindFact).Column("n.id").Where("e.src_id = ?", intentID).Order("n.id").Scan(context.Background(), &ids)
	return ids, err
}

// FindingLineage returns the sub-DAG that leads FROM the exploration root TO the
// given node: the node itself plus all its ancestors (nodes reverse-reachable by
// following edges backward), and every edge whose both endpoints are in that set.
// Used to render "how this finding was reached" — origin → … → finding. Returns
// empty (not error) for a nonexistent node.
func (s *explorationEdgeStore) FindingLineage(expID, nodeID int64) ([]*Node, []Edge, error) {
	// UNION deduplicates ancestors even if the graph contains a cycle.
	core := s.db.Core
	ancestors := core.NewSelect().ColumnExpr("?::bigint AS id", nodeID).
		Union(core.NewSelect().TableExpr("exploration_edges AS e").Column("e.src_id").
			Join("JOIN anc ON e.dst_id = anc.id").Where("e.exploration_id = ?", expID))
	nodes, err := readNodes(core.NewSelect().Table("exploration_nodes").Where("exploration_id = ?", expID).
		WithRecursive("anc", ancestors).
		Where("id IN (SELECT id FROM anc)").Order("id"))
	if err != nil || len(nodes) == 0 {
		return nil, nil, err
	}
	edges, err := readEdges(context.Background(), explorationEdges(core, expID).WithRecursive("anc", ancestors).
		Where("src_id IN (SELECT id FROM anc)").Where("dst_id IN (SELECT id FROM anc)"))
	if err != nil {
		return nil, nil, err
	}
	return nodes, edges, nil
}

// FindingIntents maps each finding id to the intent that produced it (the
// intent --yields--> finding edge; report_finding links it). Findings with no
// producing intent are absent. Precise (JOIN, no edge-scan limit).
func (s *explorationEdgeStore) FindingIntents(expID int64) (map[int64]int64, error) {
	return readFindingIntents(s.yields(expID, KindFinding))
}

// FindingIntentsTerminal is the inherited-history variant: it returns finding
// lineage only when the producing intent has reached an immutable terminal
// state. This keeps a source task's live worker topology private.
func (s *explorationEdgeStore) FindingIntentsTerminal(expID int64) (map[int64]int64, error) {
	return readFindingIntents(s.yields(expID, KindFinding).
		Join("JOIN exploration_nodes AS intent ON intent.id = e.src_id AND intent.exploration_id = e.exploration_id").
		Where("intent.kind = 'intent'").Where("intent.state IN ('done','blocked','exhausted','stopped')"))
}

func readFindingIntents(q *bun.SelectQuery) (map[int64]int64, error) {
	var rows []struct{ DstID, SrcID int64 }
	if err := q.Column("e.dst_id", "e.src_id").Scan(context.Background(), &rows); err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.DstID] = row.SrcID
	}
	return out, nil
}

// CoveredMembers maps member id → covering digest id, for ACTIVE digests only
// (§6.1 point 1). A node with no entry is not currently folded. Should a member
// carry covers edges from two digests (a torn major write), the lowest digest id
// wins deterministically — callers dedupe on this.
func (s *explorationEdgeStore) CoveredMembers(expID int64) (map[int64]int64, error) {
	var rows []struct{ DstID, SrcID int64 }
	err := s.db.Core.NewSelect().TableExpr("exploration_edges AS e").Column("e.dst_id").
		ColumnExpr("MIN(e.src_id) AS src_id").
		Join("JOIN exploration_nodes AS d ON d.id = e.src_id AND d.exploration_id = e.exploration_id").
		Where("e.exploration_id = ?", expID).Where("e.rel = ?", RelCovers).
		Where("d.kind = ?", KindDigest).Where("d.state = ?", StateDigestActive).
		Group("e.dst_id").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.DstID] = row.SrcID
	}
	return out, nil
}

// DigestMembers returns the member ids a digest covers (covers edges), sorted.
func (s *explorationEdgeStore) DigestMembers(expID, digestID int64) ([]int64, error) {
	var ids []int64
	err := explorationEdges(s.db.Core, expID).Column("dst_id").Where("src_id = ?", digestID).
		Where("rel = ?", RelCovers).Order("dst_id").Scan(context.Background(), &ids)
	return ids, err
}
