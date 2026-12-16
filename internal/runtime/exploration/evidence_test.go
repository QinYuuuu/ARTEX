package exploration

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	files "github.com/Autumn-27/artex/builder/file/finding"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type evidenceSourceFunc func(context.Context, []string, func(trafficruntime.EvidenceExchange) error) error

func (f evidenceSourceFunc) ReadEvidence(ctx context.Context, ids []string, consume func(trafficruntime.EvidenceExchange) error) error {
	return f(ctx, ids, consume)
}

type evidenceFiles struct {
	files.Store
	write   func(io.Reader, int64, string) (string, error)
	preview func(dto.TrafficEvidenceSnapshot, string, int64, int64) (dto.FindingEvidencePreview, error)
}

func (f evidenceFiles) Preview(v dto.TrafficEvidenceSnapshot, side string, offset, length int64) (dto.FindingEvidencePreview, error) {
	return f.preview(v, side, offset, length)
}

func (f evidenceFiles) WriteBody(r io.Reader, n int64, h string) (string, error) {
	return f.write(r, n, h)
}

func TestEvidenceRecordPreparesBodiesInsideAtomicOperation(t *testing.T) {
	for _, failWrite := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "file failure"}[failWrite], func(t *testing.T) {
			metadata := mockdb.NewMockEvidenceStore(t)
			locked := false
			writes := 0
			fileErr := errors.New("write failed")
			s := &findingEvidence{metadata: metadata, bodies: evidenceFiles{write: func(r io.Reader, n int64, hash string) (string, error) {
				require.True(t, locked)
				writes++
				if failWrite {
					return "", fileErr
				}
				return strings.Repeat("a", 64), nil
			}}, source: func() (trafficruntime.EvidenceReader, error) {
				require.True(t, locked)
				return evidenceSourceFunc(func(_ context.Context, ids []string, consume func(trafficruntime.EvidenceExchange) error) error {
					require.Equal(t, []string{"capture"}, ids)
					return consume(trafficruntime.EvidenceExchange{ID: "capture", URL: "https://local.invalid/", RespHead: "HTTP 200\x00\xff", Request: strings.NewReader(""), Response: strings.NewReader("")})
				}), nil
			}}
			input := db.RecordFindingInput{TaskID: 12, ExplorationID: 34}
			metadata.EXPECT().Record(mock.Anything, input, mock.Anything).RunAndReturn(func(_ context.Context, _ db.RecordFindingInput, prepare func() ([]db.PreparedTrafficEvidence, error)) (*db.RecordedFinding, error) {
				locked = true
				defer func() { locked = false }()
				prepared, err := prepare()
				if err != nil {
					return nil, err
				}
				require.Len(t, prepared, 1)
				require.Equal(t, "supporting", prepared[0].Ref.Role)
				require.Equal(t, "HTTP 200�", prepared[0].Snapshot.RespHead)
				require.Equal(t, db.TrafficSnapshotID(prepared[0].Snapshot), prepared[0].Snapshot.ID)
				return &db.RecordedFinding{FindingID: 56, NodeID: 78, Traffic: &db.FindingTraffic{Bindings: []db.FindingTrafficBinding{}}}, nil
			}).Once()
			got, err := s.Record(t.Context(), input, []dto.TrafficRef{{TrafficID: " capture "}, {TrafficID: "capture"}})
			if failWrite {
				require.ErrorIs(t, err, fileErr)
				require.Nil(t, got)
				require.Equal(t, 1, writes)
			} else {
				require.NoError(t, err)
				require.EqualValues(t, 56, got.FindingID)
				require.NotNil(t, got.Traffic.Bindings, "empty bindings must stay [] in JSON")
				require.Equal(t, 2, writes)
			}
			require.False(t, locked)
		})
	}
}

func TestPreviewBindingPinsSnapshotUntilReadCompletes(t *testing.T) {
	for _, side := range []string{"request", "response"} {
		t.Run(side, func(t *testing.T) {
			metadata := mockdb.NewMockEvidenceStore(t)
			snapshot := dto.TrafficEvidenceSnapshot{ReqHead: "request", RespHead: "response"}
			locked := false
			metadata.EXPECT().WithBinding(t.Context(), int64(5), int64(7), mock.Anything).RunAndReturn(func(_ context.Context, _, _ int64, read func(db.FindingTrafficBinding) error) error {
				locked = true
				defer func() { locked = false }()
				return read(db.FindingTrafficBinding{Snapshot: snapshot})
			}).Once()
			want := dto.FindingEvidencePreview{Content: "preview", Offset: 4}
			s := &findingEvidence{metadata: metadata, bodies: evidenceFiles{preview: func(got dto.TrafficEvidenceSnapshot, which string, offset, length int64) (dto.FindingEvidencePreview, error) {
				require.True(t, locked)
				require.Equal(t, snapshot, got)
				require.Equal(t, side, which)
				require.EqualValues(t, 4, offset)
				require.EqualValues(t, 7, length)
				return want, nil
			}}}
			head, body, err := s.PreviewBinding(t.Context(), 5, 7, side, 4, 7)
			require.NoError(t, err)
			require.False(t, locked)
			require.Equal(t, side, head)
			require.Equal(t, want, body)
		})
	}
}

func TestEvidenceBindPropagatesMissingRecorderInsideLock(t *testing.T) {
	metadata := mockdb.NewMockEvidenceStore(t)
	locked := false
	metadata.EXPECT().Bind(t.Context(), int64(9), mock.Anything).RunAndReturn(func(_ context.Context, _ int64, prepare func() ([]db.PreparedTrafficEvidence, error)) (*db.FindingTraffic, error) {
		locked = true
		defer func() { locked = false }()
		_, err := prepare()
		return nil, err
	}).Once()
	failure := errors.New("recorder unavailable")
	s := &findingEvidence{metadata: metadata, source: func() (trafficruntime.EvidenceReader, error) {
		require.True(t, locked)
		return nil, failure
	}}
	got, err := s.Bind(t.Context(), 9, []dto.TrafficRef{{TrafficID: "capture"}})
	require.ErrorIs(t, err, failure)
	require.Nil(t, got)
	require.False(t, locked)
}
