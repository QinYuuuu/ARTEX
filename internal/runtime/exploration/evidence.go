package exploration

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Autumn-27/artex/builder/file/finding"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
)

// Evidence captures immutable request and response bodies under the database
// evidence lock, then the traffic recorder lock. Reads pin the binding until
// its preview has been copied.
type Evidence interface {
	Record(context.Context, dto.RecordFindingInput, []dto.TrafficRef) (*dto.RecordedFinding, error)
	Bind(context.Context, int64, []dto.TrafficRef) (*dto.FindingTraffic, error)
	PreviewBinding(context.Context, int64, int64, string, int64, int64) (string, dto.FindingEvidencePreview, error)
}

type findingEvidence struct {
	metadata db.EvidenceStore
	bodies   finding.Store
	source   func() (trafficruntime.EvidenceReader, error)
}

func NewEvidence(cfg *config.Config, dataDir string) Evidence {
	return &findingEvidence{
		metadata: db.NewEvidenceStore(),
		bodies:   finding.New(filepath.Join(dataDir, "evidence")),
		source: func() (trafficruntime.EvidenceReader, error) {
			runtime, err := trafficruntime.Lookup(cfg)
			if err != nil {
				return nil, err
			}
			if runtime.Recorder == nil {
				return nil, errors.New("流量录制存储不可用")
			}
			return runtime.Recorder, nil
		},
	}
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
	err = source.ReadEvidence(ctx, ids, func(e trafficruntime.EvidenceExchange) error {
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

func (s *findingEvidence) PreviewBinding(ctx context.Context, id, bid int64, side string, offset, length int64) (string, dto.FindingEvidencePreview, error) {
	var head string
	var preview dto.FindingEvidencePreview
	err := s.metadata.WithBinding(ctx, id, bid, func(b dto.FindingTrafficBinding) error {
		head = b.Snapshot.ReqHead
		if side == "response" {
			head = b.Snapshot.RespHead
		}
		var err error
		preview, err = s.bodies.Preview(b.Snapshot, side, offset, length)
		return err
	})
	if err != nil {
		return "", dto.FindingEvidencePreview{}, err
	}
	return head, preview, nil
}
