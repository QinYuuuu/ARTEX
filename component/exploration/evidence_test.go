package exploration

import (
	"context"
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	files "github.com/Autumn-27/artex/builder/file/finding"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type evidenceFiles struct {
	files.Store
	copy    func([]db.TrafficEvidenceSnapshot, string) error
	install func([]db.TrafficEvidenceSnapshot, string) error
	collect func(time.Time, map[string]bool) error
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
