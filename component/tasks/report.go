package tasks

import (
	"context"
	"time"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

func (s *service) Report(ctx context.Context, id string) (string, error) {
	source, ok := s.runtime.ResolveReportTask(id)
	if !ok {
		return "", apperrors.New(apperrors.NotFound, "no active task")
	}
	// Keep the legacy scope and limits: local findings only, global assets,
	// and a best-effort report even when an individual query fails.
	findings, _ := s.explorations(source.ExplorationID).ListByKind(db.KindFinding, 1000)
	counts := map[string]int{}
	for _, typ := range []string{"root_domain", "ip", "subdomain", "app", "service", "endpoint"} {
		assets, _ := s.assets.QueryByType(typ, 100000, 0)
		if len(assets) > 0 {
			counts[typ] = len(assets)
		}
	}
	return report.Markdown(report.Input{
		Title: source.Description, Goal: source.Goal, GeneratedAt: time.Now(),
		AssetCounts: counts, Findings: findings,
	}), nil
}
