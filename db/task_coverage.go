package db

import (
	"context"

	"github.com/uptrace/bun"
)

// CoverageAsset is one in-scope asset (used for the untested backlog sample).
type CoverageAsset struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Label string `json:"label"`
}

// CoverageByType is per-asset-type coverage: total in scope vs tested.
type CoverageByType struct {
	Type   string `json:"type"`
	Total  int    `json:"total"`
	Tested int    `json:"tested"`
}

// Coverage is a task's rough asset test coverage — a reference figure for the agent,
// NOT a precise metric. Denominator = assets matching any active task_scope row;
// Tested = those anchored to at least one fact node in the exploration.
type Coverage struct {
	Enabled     bool             `json:"enabled"`     // 资产覆盖度功能是否开启；false 时其余字段为零值
	ScopeRows   int              `json:"scope_rows"`  // 0 → 范围未锚定
	Denominator int              `json:"denominator"` // 范围内资产数
	Tested      int              `json:"tested"`      // 已测(约)
	Pct         *float64         `json:"pct"`         // 覆盖度；分母 0 时 null
	ByType      []CoverageByType `json:"by_type"`     // 按资产类型的 总数/已测
}

// CoverageEnabled reports whether a task has the asset-coverage feature turned on
// (tasks.coverage_enabled). Missing row / error → true (fail open to the default),
// so unknown/legacy tasks keep the historical behavior. taskID<=0 → true.
func (s *assetStoreImpl) CoverageEnabled(taskID int64) bool {
	if taskID <= 0 {
		return true
	}
	var enabled bool
	if err := s.core.NewSelect().Table("tasks").ColumnExpr("COALESCE(coverage_enabled,true)").Where("id = ?", taskID).Scan(context.Background(), &enabled); err != nil {
		return true
	}
	return enabled
}

// coverageQuery builds the target and tested sets on one executor. Only the
// inherited view extends the denominator with exploration anchors.
func (s *assetStoreImpl) coverageQuery(taskID, expID int64, withSources bool) *bun.SelectQuery {
	const label = "COALESCE(a.url,a.domain,a.ip,a.app_name,a.root_domain,'') AS label"
	q := s.core.NewSelect()
	target := s.scopedAssets(false).Column("a.type").ColumnExpr(label)
	tested := s.core.NewSelect().TableExpr("exploration_anchors AS ea").Distinct().Column("ea.asset_id").
		Join("JOIN exploration_nodes AS en ON en.id=ea.node_id").Where("en.kind='fact'")
	if withSources {
		q.With("context_tasks", s.directTaskContext(taskID))
		anchored := s.anchoredAssets().Join("JOIN assets AS a ON a.id=ea.asset_id").
			Column("a.id", "a.type").ColumnExpr(label)
		target.Join("JOIN context_tasks AS ctx ON ctx.task_id=ts.task_id").Union(anchored)
		tested.Join("JOIN context_tasks AS ctx ON ctx.exploration_id=en.exploration_id")
	} else {
		target.Where("ts.task_id = ?", taskID)
		tested.Where("en.exploration_id = ?", expID)
	}
	return q.With("target", target).With("tested", tested)
}

func (s *assetStoreImpl) TaskCoverage(taskID, expID int64) (*Coverage, error) {
	return s.taskCoverage(taskID, expID, false)
}

func (s *assetStoreImpl) TaskCoverageWithSources(taskID int64) (*Coverage, error) {
	return s.taskCoverage(taskID, 0, true)
}

func (s *assetStoreImpl) taskCoverage(taskID, expID int64, withSources bool) (*Coverage, error) {
	ctx := context.Background()
	cov := &Coverage{ByType: []CoverageByType{}}
	scope := s.core.NewSelect().TableExpr("task_scope AS ts")
	if withSources {
		scope.With("context_tasks", s.directTaskContext(taskID)).Join("JOIN context_tasks AS ctx ON ctx.task_id=ts.task_id")
	} else {
		scope.Where("ts.task_id = ?", taskID)
	}
	// Preserve the best-effort scope count even when only the totals are available.
	cov.ScopeRows, _ = scope.Count(ctx)
	err := s.coverageQuery(taskID, expID, withSources).Table("target").
		Column("type").ColumnExpr("count(*) AS total").
		ColumnExpr("count(*) FILTER (WHERE id IN (SELECT asset_id FROM tested)) AS tested").
		Group("type").Order("type").Scan(ctx, &cov.ByType)
	if err != nil {
		return nil, err
	}
	for _, bt := range cov.ByType {
		cov.Denominator += bt.Total
		cov.Tested += bt.Tested
	}
	if cov.Denominator > 0 {
		pct := float64(cov.Tested) / float64(cov.Denominator)
		cov.Pct = &pct
	}
	return cov, nil
}

func (s *assetStoreImpl) ListUntestedAssets(taskID, expID int64, typ string, limit, offset int) ([]CoverageAsset, int, error) {
	return s.listUntested(taskID, expID, typ, limit, offset, false)
}

func (s *assetStoreImpl) ListUntestedAssetsWithSources(taskID int64, typ string, limit, offset int) ([]CoverageAsset, int, error) {
	return s.listUntested(taskID, 0, typ, limit, offset, true)
}

func (s *assetStoreImpl) listUntested(taskID, expID int64, typ string, limit, offset int, withSources bool) ([]CoverageAsset, int, error) {
	if limit <= 0 {
		limit = 10
	}
	ctx := context.Background()
	q := s.coverageQuery(taskID, expID, withSources).Table("target").
		Where("id NOT IN (SELECT asset_id FROM tested)")
	if typ != "" {
		filterAssetType(q, typ)
	}
	// Only the inherited view historically treats a failed count as fatal.
	total, err := q.Count(ctx)
	if err != nil && withSources {
		return nil, 0, err
	}
	out := []CoverageAsset{}
	err = q.Column("id", "type", "label").Order("id").Limit(limit).Offset(max(offset, 0)).Scan(ctx, &out)
	if err != nil {
		return nil, total, err
	}
	return out, total, nil
}
