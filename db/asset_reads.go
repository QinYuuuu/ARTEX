package db

import (
	"context"
	"encoding/json"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// PostgreSQL text arrays have a fixed shape. JSONB values can also contain
// legacy non-object entries, which the original reader decoded best-effort.
type assetReadRow struct {
	*Asset
	RawPorts  []byte
	RawAuth   []byte
	RawParams []byte
	RawExtra  []byte
}

func (s *assetStoreImpl) readAssets(q *bun.SelectQuery, taskID int64) ([]*Asset, error) {
	// The link key is (task_id, asset_id), so the join preserves page sizes.
	// A scope match can exist without a direct link to the current task.
	if taskID > 0 {
		q.Join("LEFT JOIN task_asset_links AS link ON link.asset_id = assets.id AND link.task_id = ?", taskID).
			ColumnExpr("link.source AS task_source, link.source_summary AS task_source_summary").
			ColumnExpr("link.source_node_id AS task_source_node_id")
	}
	var rows []assetReadRow
	err := q.Column("id", "type", "company_id", "domain", "root_domain", "ip", "port", "icp",
		"record_type", "bundle_id", "app_name", "category", "app_description", "app_icp",
		"url", "service_type", "service_name", "favicon_mmh3", "status_code", "content_length",
		"page_title", "method").
		ColumnExpr("c_segment::text AS c_segment, last_seen::text AS last_seen").
		ColumnExpr("array_to_json(task_ids) AS task_ids, array_to_json(record_value) AS record_value").
		ColumnExpr("array_to_json(bound_domains) AS bound_domains, array_to_json(technologies) AS technologies").
		ColumnExpr("array_to_json(open_ports) AS raw_ports, array_to_json(auth) AS raw_auth").
		ColumnExpr("array_to_json(params) AS raw_params, extra AS raw_extra").
		Scan(context.Background(), &rows)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	assets := make([]*Asset, len(rows))
	for i := range rows {
		r := &rows[i]
		_ = json.Unmarshal(r.RawPorts, &r.OpenPorts)
		_ = json.Unmarshal(r.RawAuth, &r.Auth)
		_ = json.Unmarshal(r.RawParams, &r.Params)
		_ = json.Unmarshal(r.RawExtra, &r.Extra)
		assets[i] = r.Asset
	}
	return assets, nil
}

func filterAssetType(q *bun.SelectQuery, typ string) *bun.SelectQuery {
	if err := postgresTextError(typ); err != nil {
		return q.Err(err)
	}
	return q.Where("type = ?", typ)
}

func (s *assetStoreImpl) selectAssets(typ string) *bun.SelectQuery {
	q := s.core.NewSelect().Table("assets")
	if typ != "" {
		filterAssetType(q, typ)
	}
	return q
}

// A nonpositive limit leaves company and task views unbounded. Type and
// DSL queries supply their own default before applying the same ordering.
func assetPage(q *bun.SelectQuery, limit, offset int) *bun.SelectQuery {
	q.Order("assets.last_seen DESC", "assets.id DESC")
	if limit > 0 {
		q.Limit(limit)
	}
	if offset > 0 {
		q.Offset(offset)
	}
	return q
}

func (s *assetStoreImpl) QueryByType(typ string, limit, offset int) ([]*Asset, error) {
	if limit <= 0 {
		limit = 50
	}
	q := filterAssetType(s.core.NewSelect().Table("assets"), typ)
	return s.readAssets(assetPage(q, limit, offset), 0)
}

func (s *assetStoreImpl) CountByType(typ string) (int, error) {
	return filterAssetType(s.core.NewSelect().Table("assets"), typ).Count(context.Background())
}

func (s *assetStoreImpl) QueryByCompany(companyID int64, typ string, limit, offset int) ([]*Asset, error) {
	q := s.selectAssets(typ).Where("company_id = ?", companyID)
	return s.readAssets(assetPage(q, limit, offset), 0)
}

func (s *assetStoreImpl) CountByCompany(companyID int64, typ string) (int, error) {
	return s.selectAssets(typ).Where("company_id = ?", companyID).Count(context.Background())
}

func (s *assetStoreImpl) QueryByTask(taskID int64, typ string, limit, offset int) ([]*Asset, error) {
	q := s.selectAssets(typ).Where("? = ANY(task_ids)", taskID)
	return s.readAssets(assetPage(q, limit, offset), taskID)
}

func (s *assetStoreImpl) CountByTask(taskID int64, typ string) (int, error) {
	return s.selectAssets(typ).Where("? = ANY(task_ids)", taskID).Count(context.Background())
}

func (s *assetStoreImpl) CountsByTypeForTask(taskID int64) (map[string]int, error) {
	return assetTypeCounts(s.selectAssets("").Where("? = ANY(task_ids)", taskID))
}

func (s *assetStoreImpl) CountsByType() (map[string]int, error) {
	return assetTypeCounts(s.selectAssets(""))
}

func assetTypeCounts(q *bun.SelectQuery) (map[string]int, error) {
	var rows []struct {
		Type  string
		Total int
	}
	err := q.Column("type").ColumnExpr("count(*) AS total").Group("type").Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[row.Type] = row.Total
	}
	return counts, nil
}

// GetByIDs returns matching rows once each, newest first.
func (s *assetStoreImpl) GetByIDs(ids []int64) ([]*Asset, error) {
	return s.GetByIDsInScope(0, ids)
}

func (s *assetStoreImpl) GetByIDsInScope(taskID int64, ids []int64) ([]*Asset, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	q := s.selectAssets("").Where("id = ANY(?::bigint[])", pgdialect.Array(ids))
	if taskID > 0 {
		s.inDeclaredScope(q, taskID)
		assetPage(q, 0, 0)
	} else {
		q.Order("assets.last_seen DESC")
	}
	return s.readAssets(q, taskID)
}

// Bind DSL arguments locally to their predicate. Bun groups it independently
// of the type and task constraints, including when the root expression is OR.
func (s *assetStoreImpl) selectDSL(dsl, typ string, taskID int64) (*bun.SelectQuery, error) {
	node, err := ParseDSL(dsl)
	if err != nil {
		return nil, err
	}
	where, args, err := buildDSLWhere(node)
	if err != nil {
		return nil, err
	}
	if err := postgresTextError(dsl); err != nil {
		return nil, err
	}
	q := s.selectAssets(typ).Where(where, args...)
	if taskID > 0 {
		q.Where("? = ANY(task_ids)", taskID)
	}
	return q, nil
}

func (s *assetStoreImpl) CountDSL(dsl, typ string, taskID int64) (int, error) {
	q, err := s.selectDSL(dsl, typ, taskID)
	if err != nil {
		return 0, err
	}
	return q.Count(context.Background())
}

func (s *assetStoreImpl) QueryDSL(dsl, typ string, taskID int64, limit, offset int) ([]*Asset, error) {
	q, err := s.selectDSL(dsl, typ, taskID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	return s.readAssets(assetPage(q, limit, offset), taskID)
}

// Declared scope includes direct sources and is independent of task_ids.
func (s *assetStoreImpl) QueryDSLInScope(dsl, typ string, taskID int64, limit, offset int) ([]*Asset, error) {
	q, err := s.selectDSL(dsl, typ, 0)
	if err != nil {
		return nil, err
	}
	if taskID > 0 {
		s.inDeclaredScope(q, taskID)
	}
	if limit <= 0 {
		limit = 50
	}
	return s.readAssets(assetPage(q, limit, offset), taskID)
}
