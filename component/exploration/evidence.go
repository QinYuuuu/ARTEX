package exploration

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/Autumn-27/artex/builder/file/finding"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
)

// findingEvidence coordinates exports and collection.
type findingEvidence struct {
	metadata db.EvidenceStore
	bodies   finding.Store
	capture  explorationruntime.Evidence
}

func newFindingEvidence(cfg *config.Config, dataDir string) (*findingEvidence, error) {
	return &findingEvidence{
		metadata: db.NewEvidenceStore(),
		bodies:   finding.New(filepath.Join(dataDir, "evidence")),
		capture:  explorationruntime.NewEvidence(cfg, dataDir),
	}, nil
}

// NewFindingEvidence creates no workers and borrows initialized resources.
func NewFindingEvidence(cfg *config.Config, dataDir string) (component.FindingEvidence, error) {
	s, err := newFindingEvidence(cfg, dataDir)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// StageFindingsExport freezes bindings/report versions and makes private body
// copies before the HTTP response is started. The caller owns and removes dest.
func (s *findingEvidence) StageFindingsExport(ctx context.Context, findings []*db.DBFinding, dest string, copyBodies bool) error {
	ids := make([]int64, len(findings))
	for i, finding := range findings {
		ids[i] = finding.ID
	}
	return s.metadata.WithExport(ctx, ids, func(exports []db.FindingEvidenceExport) error {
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
			return s.bodies.CopySnapshots(snapshots, dest)
		}
		return nil
	})
}

func (s *findingEvidence) Record(ctx context.Context, in dto.RecordFindingInput, refs []dto.TrafficRef) (*dto.RecordedFinding, error) {
	return s.capture.Record(ctx, in, refs)
}

func (s *findingEvidence) Bind(ctx context.Context, findingID int64, refs []dto.TrafficRef) (*dto.FindingTraffic, error) {
	return s.capture.Bind(ctx, findingID, refs)
}

func (s *findingEvidence) WithBinding(ctx context.Context, findingID, bindingID int64, fn func(dto.FindingTrafficBinding) error) error {
	return s.metadata.WithBinding(ctx, findingID, bindingID, fn)
}

// Binding resolves one binding's metadata under the evidence lock and releases
// the lock before returning. Callers that then stream a body to a client must
// use this instead of WithBinding: verifyFile+io.Copy is O(body size), so a
// large download (or a slow client) holding the evidence lock would block every
// evidence write process-wide. Reading the blob afterwards is safe — blobs are
// content-addressed and GC only reaps unreferenced files after a 24h grace
// period, and an already-open fd survives an unlink regardless.
func (s *findingEvidence) Binding(ctx context.Context, findingID, bindingID int64) (dto.FindingTrafficBinding, error) {
	var out dto.FindingTrafficBinding
	err := s.WithBinding(ctx, findingID, bindingID, func(b dto.FindingTrafficBinding) error {
		out = b
		return nil
	})
	return out, err
}

func (s *findingEvidence) OpenBody(snapshot dto.TrafficEvidenceSnapshot, side string) (*os.File, int64, error) {
	return s.bodies.OpenBody(snapshot, side)
}

func (s *findingEvidence) Collect(ctx context.Context, now time.Time) error {
	return s.metadata.Collect(ctx, now, func(refs map[string]bool) error { return s.bodies.Collect(now, refs) })
}

func (s *findingEvidence) Preview(snapshot dto.TrafficEvidenceSnapshot, side string, offset, length int64) (dto.FindingEvidencePreview, error) {
	return s.bodies.Preview(snapshot, side, offset, length)
}
