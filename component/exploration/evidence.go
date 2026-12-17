package exploration

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// stageFindingsExport freezes bindings/report versions and makes private body
// copies before the HTTP response is started. The caller owns and removes dest.
func (s *service) stageFindingsExport(ctx context.Context, findings []*db.DBFinding, dest string, copyBodies bool) error {
	ids := make([]int64, len(findings))
	for i, finding := range findings {
		ids[i] = finding.ID
	}
	return s.evidenceMetadata.WithExport(ctx, ids, func(exports []db.FindingEvidenceExport) error {
		var snapshots []dto.TrafficEvidenceSnapshot
		for i, item := range exports {
			finding := findings[i]
			finding.Report = item.Report
			finding.TrafficBindings = item.Traffic.Bindings
			finding.TrafficCount = len(item.Traffic.Bindings)
			finding.EvidenceVersion = item.Traffic.Version
			finding.ReportEvidenceVersion = item.Traffic.ReportVersion
			for _, binding := range item.Traffic.Bindings {
				snapshots = append(snapshots, binding.Snapshot)
			}
		}
		if copyBodies {
			return s.evidenceBodies.CopySnapshots(snapshots, dest)
		}
		return nil
	})
}

func (s *service) WithBinding(ctx context.Context, findingID, bindingID int64, fn func(dto.FindingTrafficBinding) error) error {
	return s.evidenceMetadata.WithBinding(ctx, findingID, bindingID, fn)
}

func (s *service) Collect(ctx context.Context, now time.Time) error {
	return s.evidenceMetadata.Collect(ctx, now, func(refs map[string]bool) error {
		return s.evidenceBodies.Collect(now, refs)
	})
}

func (s *service) Preview(snapshot dto.TrafficEvidenceSnapshot, side string, offset, length int64) (dto.FindingEvidencePreview, error) {
	return s.evidenceBodies.Preview(snapshot, side, offset, length)
}
