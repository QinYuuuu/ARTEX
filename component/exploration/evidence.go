package exploration

import (
	"context"
	"errors"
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

// findingEvidence coordinates exports, archive restoration and collection.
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

// CopySnapshots is used by both report downloads and portable task archives.
// The destination owns real copies, never links into either disposable store.
func (s *findingEvidence) CopySnapshots(ctx context.Context, snapshots []dto.TrafficEvidenceSnapshot, dest string) error {
	return s.metadata.WithLock(ctx, func() error { return s.bodies.CopySnapshots(snapshots, dest) })
}

func (s *findingEvidence) OpenBody(snapshot dto.TrafficEvidenceSnapshot, side string) (*os.File, int64, error) {
	return s.bodies.OpenBody(snapshot, side)
}

// WithInstalledSnapshots pins bodies until metadata restoration ends.
// restore must not acquire another evidence advisory lock.
func (s *findingEvidence) WithInstalledSnapshots(ctx context.Context, snapshots []dto.TrafficEvidenceSnapshot, source string, restore func() error) error {
	return s.metadata.WithLock(ctx, func() error {
		for _, v := range snapshots {
			if v.ID != db.TrafficSnapshotID(v) {
				return errors.New("归档证据快照元数据哈希不匹配")
			}
			if err := s.bodies.InstallSnapshots([]dto.TrafficEvidenceSnapshot{v}, source); err != nil {
				return err
			}
		}
		return restore()
	})
}
func (s *findingEvidence) Collect(ctx context.Context, now time.Time) error {
	return s.metadata.Collect(ctx, now, func(refs map[string]bool) error { return s.bodies.Collect(now, refs) })
}

func (s *findingEvidence) Preview(snapshot dto.TrafficEvidenceSnapshot, side string, offset, length int64) (dto.FindingEvidencePreview, error) {
	return s.bodies.Preview(snapshot, side, offset, length)
}
