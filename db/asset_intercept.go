package db

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// AssetInterceptRule is one row of asset_intercept_rules — a global asset
// blocklist entry. Unlike intercept_rules (which matches tool name / input),
// these match the *target asset*: an exact/fuzzy domain·ip·url, or a CIDR range.
// This layer only stores rules; the matching/enforcement logic lives elsewhere.
type AssetInterceptRule struct {
	ID      int64  `json:"id"`
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"` // exact_domain|exact_ip|exact_url|fuzzy_domain|fuzzy_ip|fuzzy_url|cidr
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
	Builtin bool   `json:"builtin"`
	// Action 仅用于任务级规则：'block'=拦截 'allow'=允许(白名单)。
	// 全局规则(asset_intercept_rules)不带此列，恒为空，视为拦截。
	Action    string    `json:"action,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const assetInterceptRuleCols = `id, enabled, kind, pattern, note, builtin, created_at, updated_at`

// AssetInterceptStore owns persistence for the global asset blocklist.
type AssetInterceptStore interface {
	List(context.Context) ([]AssetInterceptRule, error)
	Create(context.Context, AssetInterceptRule) (AssetInterceptRule, error)
	Update(context.Context, int64, AssetInterceptRule) (AssetInterceptRule, error)
	Delete(context.Context, int64) error
	Toggle(context.Context, int64, bool) error
}

type assetInterceptStore struct{ db *DB }

func NewAssetInterceptStore() AssetInterceptStore { return NewAssetInterceptStoreWithDB(GetDB()) }
func NewAssetInterceptStoreWithDB(pg *DB) AssetInterceptStore {
	if pg == nil {
		return nil
	}
	return &assetInterceptStore{db: pg}
}

func (s *assetInterceptStore) List(ctx context.Context) ([]AssetInterceptRule, error) {
	return listAssetInterceptRules(ctx, s.db.Core.NewSelect())
}

func listAssetInterceptRules(ctx context.Context, q *bun.SelectQuery) ([]AssetInterceptRule, error) {
	var rows []AssetInterceptRule
	err := q.Table("asset_intercept_rules").ColumnExpr(assetInterceptRuleCols).
		OrderExpr("builtin DESC, id DESC").Scan(ctx, &rows)
	return rows, err
}

func (s *assetInterceptStore) Create(ctx context.Context, in AssetInterceptRule) (AssetInterceptRule, error) {
	// Only editable fields are accepted; the database supplies IDs and timestamps.
	values := map[string]any{"enabled": in.Enabled, "kind": in.Kind, "pattern": in.Pattern, "note": in.Note, "builtin": false}
	var row AssetInterceptRule
	err := s.db.Core.NewInsert().Model(&values).Table("asset_intercept_rules").Returning(assetInterceptRuleCols).Scan(ctx, &row)
	return row, err
}

func (s *assetInterceptStore) Update(ctx context.Context, id int64, in AssetInterceptRule) (AssetInterceptRule, error) {
	var row AssetInterceptRule
	err := s.db.Core.NewUpdate().Table("asset_intercept_rules").
		Set("enabled = ?", in.Enabled).Set("kind = ?", in.Kind).Set("pattern = ?", in.Pattern).Set("note = ?", in.Note).
		Where("id = ?", id).Returning(assetInterceptRuleCols).Scan(ctx, &row)
	return row, err
}

func (s *assetInterceptStore) Delete(ctx context.Context, id int64) error {
	_, err := s.db.Core.NewDelete().Table("asset_intercept_rules").Where("id = ?", id).Exec(ctx)
	return err
}

func (s *assetInterceptStore) Toggle(ctx context.Context, id int64, enabled bool) error {
	_, err := s.db.Core.NewUpdate().Table("asset_intercept_rules").Set("enabled = ?", enabled).Where("id = ?", id).Exec(ctx)
	return err
}

// Existing rule readers delegate to the same Store without opening another pool.
func (d *DB) ListAssetInterceptRules() ([]AssetInterceptRule, error) {
	return NewAssetInterceptStoreWithDB(d).List(context.Background())
}
