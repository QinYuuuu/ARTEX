package exploration

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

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
	copy    func([]db.TrafficEvidenceSnapshot, string) error
	install func([]db.TrafficEvidenceSnapshot, string) error
	collect func(time.Time, map[string]bool) error
}

func (f evidenceFiles) WriteBody(r io.Reader, n int64, h string) (string, error) {
	return f.write(r, n, h)
}
func (f evidenceFiles) CopySnapshots(s []db.TrafficEvidenceSnapshot, dest string) error {
	return f.copy(s, dest)
}
func (f evidenceFiles) InstallSnapshots(s []db.TrafficEvidenceSnapshot, source string) error {
	return f.install(s, source)
}
func (f evidenceFiles) Collect(now time.Time, refs map[string]bool) error {
	return f.collect(now, refs)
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

func TestEvidenceExportUsesFrozenMetadataAndCopiesUnderLock(t *testing.T) {
	metadata := mockdb.NewMockEvidenceStore(t)
	locked := false
	snap := db.TrafficEvidenceSnapshot{ID: "snapshot"}
	rows := []*db.DBFinding{{ID: 5, Report: "old", EvidenceVersion: 1}}
	s := &findingEvidence{metadata: metadata, bodies: evidenceFiles{copy: func(snapshots []db.TrafficEvidenceSnapshot, dest string) error {
		require.True(t, locked)
		require.Equal(t, []db.TrafficEvidenceSnapshot{snap}, snapshots)
		require.Equal(t, "stage", dest)
		require.Equal(t, "frozen", rows[0].Report)
		require.EqualValues(t, 3, rows[0].EvidenceVersion)
		require.EqualValues(t, 2, rows[0].ReportEvidenceVersion)
		require.Equal(t, 1, rows[0].TrafficCount)
		return nil
	}}}
	metadata.EXPECT().WithExport(mock.Anything, []int64{5}, mock.Anything).RunAndReturn(func(_ context.Context, _ []int64, copy func([]db.FindingEvidenceExport) error) error {
		locked = true
		defer func() { locked = false }()
		return copy([]db.FindingEvidenceExport{{FindingID: 5, Report: "frozen", Traffic: &db.FindingTraffic{Version: 3, ReportVersion: 2, Bindings: []db.FindingTrafficBinding{{Snapshot: snap}}}}})
	}).Once()
	require.NoError(t, s.StageFindingsExport(t.Context(), rows, "stage", true))
}

func TestEvidenceRestoreAndCollectionHoldMetadataLock(t *testing.T) {
	for _, outcome := range []string{"success", "tampered metadata", "file failure", "restore failure"} {
		t.Run(outcome, func(t *testing.T) {
			metadata := mockdb.NewMockEvidenceStore(t)
			locked := false
			installed, restored := false, false
			failure := errors.New("fixture failure")
			s := &findingEvidence{metadata: metadata, bodies: evidenceFiles{install: func(_ []db.TrafficEvidenceSnapshot, source string) error {
				require.True(t, locked)
				require.Equal(t, "archive", source)
				installed = true
				if outcome == "file failure" {
					return failure
				}
				return nil
			}}}
			metadata.EXPECT().WithLock(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, fn func() error) error {
				locked = true
				defer func() { locked = false }()
				return fn()
			}).Once()
			snap := db.TrafficEvidenceSnapshot{URL: "https://local.invalid/"}
			snap.ID = db.TrafficSnapshotID(snap)
			if outcome == "tampered metadata" {
				snap.URL = "changed"
			}
			err := s.WithInstalledSnapshots(t.Context(), []db.TrafficEvidenceSnapshot{snap}, "archive", func() error {
				require.True(t, locked)
				require.True(t, installed)
				restored = true
				if outcome == "restore failure" {
					return failure
				}
				return nil
			})
			if outcome == "success" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, outcome != "tampered metadata", installed)
			require.Equal(t, outcome == "success" || outcome == "restore failure", restored)
		})
	}
	metadata := mockdb.NewMockEvidenceStore(t)
	now := time.Now()
	locked := false
	s := &findingEvidence{metadata: metadata, bodies: evidenceFiles{collect: func(at time.Time, refs map[string]bool) error {
		require.True(t, locked)
		require.Equal(t, now, at)
		require.Equal(t, map[string]bool{"live": true}, refs)
		return nil
	}}}
	metadata.EXPECT().Collect(mock.Anything, now, mock.Anything).RunAndReturn(func(_ context.Context, _ time.Time, collect func(map[string]bool) error) error {
		locked = true
		defer func() { locked = false }()
		return collect(map[string]bool{"live": true})
	}).Once()
	require.NoError(t, s.Collect(t.Context(), now))
}
