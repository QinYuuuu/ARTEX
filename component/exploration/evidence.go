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
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	legacytraffic "github.com/Autumn-27/artex/internal/compat/traffic"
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
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &findingEvidence{
		metadata: db.NewEvidenceStoreWithDB(pg),
		bodies:   finding.New(filepath.Join(dataDir, "evidence")),
		source: func() (evidenceSource, error) {
			runtime, err := legacytraffic.Get(cfg)
			if err != nil {
				return nil, err
			}
			return runtime.Source(), nil
		},
	}, nil
}

// NewFindingEvidence creates no workers and borrows initialized resources.
func NewFindingEvidence(cfg *config.Config, dataDir string) (component.FindingEvidence, error) {
	s, err := newFindingEvidence(cfg, dataDir)
	if err != nil {
		return nil, err
	}
	return &findingEvidenceAPI{store: s}, nil
}

// StageFindingsExport freezes bindings/report versions and makes private body
// copies before the HTTP response is started. The caller owns and removes dest.
func (s *findingEvidence) StageFindingsExport(ctx context.Context, findings []*db.DBFinding, dest string, copyBodies bool) error {
	ids := make([]int64, len(findings))
	for i, finding := range findings {
		ids[i] = finding.ID
	}
	return s.metadata.WithExport(ctx, ids, func(exports []db.FindingEvidenceExport) error {
		var snapshots []db.TrafficEvidenceSnapshot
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

func (s *findingEvidence) prepare(ctx context.Context, refs []db.TrafficRef) ([]db.PreparedTrafficEvidence, error) {
	refs, err := db.NormalizeTrafficRefs(refs)
	if err != nil {
		return nil, err
	}
	out := make([]db.PreparedTrafficEvidence, 0, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	ids := make([]string, len(refs))
	byID := map[string]db.TrafficRef{}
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
		v := db.TrafficEvidenceSnapshot{SourceTrafficID: e.ID, CapturedAt: e.TS, URL: e.URL, Method: e.Method, Status: e.Status, ContentType: e.ContentType,
			ReqHead: e.ReqHead, RespHead: e.RespHead, ReqHash: rh, RespHash: ph, ReqLen: e.ReqLen, RespLen: e.RespLen}
		// Raw wire bytes: normalize once here so the ID, the stored row and every
		// downstream consumer (archive, API responses) all see the same text.
		v = v.Normalize()
		v.ID = db.TrafficSnapshotID(v)
		out = append(out, db.PreparedTrafficEvidence{Ref: byID[e.ID], Snapshot: v})
		return nil
	})
	return out, err
}

func (s *findingEvidence) Record(ctx context.Context, in db.RecordFindingInput, refs []db.TrafficRef) (*db.RecordedFinding, error) {
	return s.metadata.Record(ctx, in, func() ([]db.PreparedTrafficEvidence, error) { return s.prepare(ctx, refs) })
}

func (s *findingEvidence) Bind(ctx context.Context, findingID int64, refs []db.TrafficRef) (*db.FindingTraffic, error) {
	return s.metadata.Bind(ctx, findingID, func() ([]db.PreparedTrafficEvidence, error) { return s.prepare(ctx, refs) })
}

func (s *findingEvidence) WithBinding(ctx context.Context, findingID, bindingID int64, fn func(db.FindingTrafficBinding) error) error {
	return s.metadata.WithBinding(ctx, findingID, bindingID, fn)
}

// Binding resolves one binding's metadata under the evidence lock and releases
// the lock before returning. Callers that then stream a body to a client must
// use this instead of WithBinding: verifyFile+io.Copy is O(body size), so a
// large download (or a slow client) holding WithEvidenceTx would block every
// evidence write process-wide. Reading the blob afterwards is safe — blobs are
// content-addressed and GC only reaps unreferenced files after a 24h grace
// period, and an already-open fd survives an unlink regardless.
func (s *findingEvidence) Binding(ctx context.Context, findingID, bindingID int64) (db.FindingTrafficBinding, error) {
	var out db.FindingTrafficBinding
	err := s.WithBinding(ctx, findingID, bindingID, func(b db.FindingTrafficBinding) error {
		out = b
		return nil
	})
	return out, err
}

// CopySnapshots is used by both report downloads and portable task archives.
// The destination owns real copies, never links into either disposable store.
func (s *findingEvidence) CopySnapshots(ctx context.Context, snapshots []db.TrafficEvidenceSnapshot, dest string) error {
	return s.metadata.WithLock(ctx, func() error { return s.bodies.CopySnapshots(snapshots, dest) })
}

func (s *findingEvidence) OpenBody(snapshot db.TrafficEvidenceSnapshot, side string) (*os.File, int64, error) {
	return s.bodies.OpenBody(snapshot, side)
}

// WithInstalledSnapshots pins bodies until metadata restoration ends.
// restore must not acquire another evidence advisory lock.
func (s *findingEvidence) WithInstalledSnapshots(ctx context.Context, snapshots []db.TrafficEvidenceSnapshot, source string, restore func() error) error {
	return s.metadata.WithLock(ctx, func() error {
		for _, v := range snapshots {
			if v.ID != db.TrafficSnapshotID(v) {
				return errors.New("归档证据快照元数据哈希不匹配")
			}
			if err := s.bodies.InstallSnapshots([]db.TrafficEvidenceSnapshot{v}, source); err != nil {
				return err
			}
		}
		return restore()
	})
}
func (s *findingEvidence) Collect(ctx context.Context, now time.Time) error {
	return s.metadata.Collect(ctx, now, func(refs map[string]bool) error { return s.bodies.Collect(now, refs) })
}

// findingEvidenceAPI exposes values to Agent/archive callers. HTTP operations
// use the same implementation internally, without exposing persistent records.
type findingEvidenceAPI struct{ store *findingEvidence }

func evidenceTrafficDTO(in *db.FindingTraffic) *dto.FindingTraffic {
	if in == nil {
		return nil
	}
	return &dto.FindingTraffic{FindingID: in.FindingID, Version: in.Version, ReportVersion: in.ReportVersion, Bindings: trafficBindings(in.Bindings)}
}
func evidenceRefs(in []dto.TrafficRef) []db.TrafficRef {
	out := make([]db.TrafficRef, len(in))
	for i, v := range in {
		out[i] = db.TrafficRef(v)
	}
	return out
}
func evidenceSnapshots(in []dto.TrafficEvidenceSnapshot) []db.TrafficEvidenceSnapshot {
	out := make([]db.TrafficEvidenceSnapshot, len(in))
	for i, v := range in {
		out[i] = db.TrafficEvidenceSnapshot(v)
	}
	return out
}
func (s *findingEvidenceAPI) Record(ctx context.Context, in dto.RecordFindingInput, refs []dto.TrafficRef) (*dto.RecordedFinding, error) {
	out, err := s.store.Record(ctx, db.RecordFindingInput(in), evidenceRefs(refs))
	if err != nil {
		return nil, err
	}
	return &dto.RecordedFinding{FindingID: out.FindingID, NodeID: out.NodeID, Traffic: evidenceTrafficDTO(out.Traffic)}, nil
}
func (s *findingEvidenceAPI) Bind(ctx context.Context, id int64, refs []dto.TrafficRef) (*dto.FindingTraffic, error) {
	out, err := s.store.Bind(ctx, id, evidenceRefs(refs))
	return evidenceTrafficDTO(out), err
}
func (s *findingEvidenceAPI) WithBinding(ctx context.Context, id, bid int64, fn func(dto.FindingTrafficBinding) error) error {
	return s.store.WithBinding(ctx, id, bid, func(b db.FindingTrafficBinding) error { return fn(trafficBinding(b)) })
}
func (s *findingEvidenceAPI) CopySnapshots(ctx context.Context, snapshots []dto.TrafficEvidenceSnapshot, dest string) error {
	return s.store.CopySnapshots(ctx, evidenceSnapshots(snapshots), dest)
}
func (s *findingEvidenceAPI) WithInstalledSnapshots(ctx context.Context, snapshots []dto.TrafficEvidenceSnapshot, source string, restore func() error) error {
	return s.store.WithInstalledSnapshots(ctx, evidenceSnapshots(snapshots), source, restore)
}
func (s *findingEvidenceAPI) Collect(ctx context.Context, now time.Time) error {
	return s.store.Collect(ctx, now)
}

func (s *findingEvidence) Preview(snapshot db.TrafficEvidenceSnapshot, side string, offset, length int64) (dto.FindingEvidencePreview, error) {
	return s.bodies.Preview(snapshot, side, offset, length)
}
