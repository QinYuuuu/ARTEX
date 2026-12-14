package db

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/uptrace/bun"
)

// ExplorationAnchorStore links nodes and assets through exploration_anchors.
type ExplorationAnchorStore interface {
	AssetRefsWithSources(expID, assetID int64) ([]AssetRef, error)

	Anchor(nodeID, assetID int64) error
	AssetRefs(expID, assetID int64) ([]AssetRef, error)
	NodeAssets(expID int64, ids []int64) (map[int64][]int64, error)
}

type explorationAnchorStore struct{ explorationSourceStore }

// NewExplorationAnchorStore uses the initialized shared pool.
func NewExplorationAnchorStore() ExplorationAnchorStore {
	return NewExplorationAnchorStoreWithDB(GetDB())
}

// NewExplorationAnchorStoreWithDB borrows the caller's database.
func NewExplorationAnchorStoreWithDB(d *DB) ExplorationAnchorStore {
	if d == nil {
		return nil
	}
	return &explorationAnchorStore{explorationSourceStore{db: d}}
}

// Anchor records a node→asset reference edge (many-to-many): it captures which
// global assets an exploration node touched, as lineage/provenance. The asset
// graph itself is global and shared — anchoring no longer gates visibility (any
// task may read any asset via search); it only preserves the reasoning trail.
// Idempotent.
func (s *explorationAnchorStore) Anchor(nodeID, assetID int64) error {
	if nodeID <= 0 || assetID <= 0 {
		return nil
	}
	return insertAnchor(context.Background(), s.db.Core.NewInsert(), nodeID, assetID)
}

func insertAnchor(ctx context.Context, q *bun.InsertQuery, nodeID, assetID int64) error {
	values := map[string]any{"node_id": nodeID, "asset_id": assetID}
	_, err := q.Table("exploration_anchors").Model(&values).On("CONFLICT DO NOTHING").Exec(ctx)
	return err
}

// AssetRef is a compact exploration node (intent/fact/finding) that references an
// asset via an anchor — for the coverage graph's node drawer.
type AssetRef struct {
	ID           int64  `json:"id"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	Summary      string `json:"summary"`
	SourceTaskID int64  `json:"source_task_id,omitempty"`
	Inherited    bool   `json:"inherited,omitempty"`
}

// AssetRefs returns the intents / facts / findings in THIS exploration anchored to
// the given asset id (newest first) — what this task tested / concluded about it.
func (s *explorationAnchorStore) AssetRefs(expID, assetID int64) ([]AssetRef, error) {
	if assetID <= 0 {
		return []AssetRef{}, nil
	}
	var rows []struct {
		AssetRef
		Payload json.RawMessage
	}
	err := s.db.Core.NewSelect().TableExpr("exploration_anchors AS a").
		Column("n.id", "n.kind", "n.state", "n.payload").
		Join("JOIN exploration_nodes AS n ON n.id = a.node_id").
		Where("a.asset_id = ?", assetID).Where("n.exploration_id = ?", expID).
		Where("n.kind IN ('intent','fact','finding')").Order("n.id DESC").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	out := make([]AssetRef, 0, len(rows))
	for _, row := range rows {
		r := row.AssetRef
		var p map[string]any
		_ = json.Unmarshal(row.Payload, &p)
		for _, k := range []string{"summary", "text"} {
			if v, ok := p[k].(string); ok && strings.TrimSpace(v) != "" {
				r.Summary = v
				break
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// NodeAssets maps each of the given node ids → the asset ids it is anchored to
// (exploration_anchors). Used to group cold digests by asset (§6.2 index).
func (s *explorationAnchorStore) NodeAssets(expID int64, ids []int64) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct{ NodeID, AssetID int64 }
	err := s.db.Core.NewSelect().TableExpr("exploration_anchors AS a").Column("a.node_id", "a.asset_id").
		Join("JOIN exploration_nodes AS n ON n.id = a.node_id").
		Where("n.exploration_id = ?", expID).Where("a.node_id IN (?)", bun.In(ids)).Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.NodeID] = append(out[row.NodeID], row.AssetID)
	}
	return out, nil
}
