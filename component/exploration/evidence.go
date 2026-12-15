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
	"github.com/Autumn-27/artex/internal/trafficruntime"
	"github.com/Autumn-27/artex/traffic"
)

type evidenceSource interface {
	ReadEvidence(context.Context, []string, func(traffic.EvidenceExchange) error) error
}

// findingEvidence coordinates PostgreSQL and immutable files. Callbacks retain
// the database -> traffic lock order and existing commit boundaries.
type findingEvidence struct {
	metadata db.EvidenceStore
	bodies   finding.Store
	source   func() (evidenceSource, error)
}

func newFindingEvidence(cfg *config.Config, dataDir string) (*findingEvidence, error) {
	return &findingEvidence{
		metadata: db.NewEvidenceStore(),
		bodies:   finding.New(filepath.Join(dataDir, "evidence")),
		source: func() (evidenceSource, error) {
			runtime, err := trafficruntime.Lookup(cfg)
			if err != nil {
				return nil, err
			}
			return runtime.Recorder, nil
		},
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

func (s *findingEvidence) prepare(ctx context.Context, refs []dto.TrafficRef) ([]db.PreparedTrafficEvidence, error) {
	refs, err := db.NormalizeTrafficRefs(refs)
	if err != nil {
		return nil, err
	}
	out := make([]db.PreparedTrafficEvidence, 0, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	ids := make([]string, len(refs))
	byID := map[string]dto.TrafficRef{}
	for i, ref := range refs {
		ids[i] = ref.TrafficID
		byID[ref.TrafficID] = ref
	}
	source, err := s.source()
	if err != nil {
		return nil, err
	}
	err = source.ReadEvidence(ctx, ids, func(e traffic.EvidenceExchange) error {
		rh, err := s.bodies.WriteBody(e.Request, e.ReqLen, e.ReqHash)
		if err != nil {
			return err
		}
		ph, err := s.bodies.WriteBody(e.Response, e.RespLen, e.RespHash)
		if err != nil {
			return err
		}
		v := dto.TrafficEvidenceSnapshot{SourceTrafficID: e.ID, CapturedAt: e.TS, URL: e.URL, Method: e.Method, Status: e.Status, ContentType: e.ContentType,
			ReqHead: e.ReqHead, RespHead: e.RespHead, ReqHash: rh, RespHash: ph, ReqLen: e.ReqLen, RespLen: e.RespLen}
		// Raw wire bytes: normalize once here so the ID, the stored row and every
		// downstream consumer (archive, API responses) all see the same text.
		v = db.NormalizeTrafficSnapshot(v)
		v.ID = db.TrafficSnapshotID(v)
		out = append(out, db.PreparedTrafficEvidence{Ref: byID[e.ID], Snapshot: v})
		return nil
	})
	return out, err
}

func (s *findingEvidence) Record(ctx context.Context, in dto.RecordFindingInput, refs []dto.TrafficRef) (*dto.RecordedFinding, error) {
	return s.metadata.Record(ctx, in, func() ([]db.PreparedTrafficEvidence, error) { return s.prepare(ctx, refs) })
}

func (s *findingEvidence) Bind(ctx context.Context, findingID int64, refs []dto.TrafficRef) (*dto.FindingTraffic, error) {
	return s.metadata.Bind(ctx, findingID, func() ([]db.PreparedTrafficEvidence, error) { return s.prepare(ctx, refs) })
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
