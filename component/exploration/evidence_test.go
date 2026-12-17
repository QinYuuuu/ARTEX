package exploration

import (
	"context"
	"testing"
	"time"

	mockfinding "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/finding"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestEvidenceExportUsesFrozenMetadataAndCopiesUnderLock(t *testing.T) {
	metadata := mockdb.NewMockEvidenceStore(t)
	locked := false
	snap := db.TrafficEvidenceSnapshot{ID: "snapshot"}
	rows := []*db.DBFinding{{ID: 5, Report: "old", EvidenceVersion: 1}}
	bodies := mockfinding.NewMockStore(t)
	s := &findingEvidence{metadata: metadata, bodies: bodies}
	bodies.EXPECT().CopySnapshots([]db.TrafficEvidenceSnapshot{snap}, "stage").Run(func([]db.TrafficEvidenceSnapshot, string) {
		require.True(t, locked)
		require.Equal(t, "frozen", rows[0].Report)
		require.EqualValues(t, 3, rows[0].EvidenceVersion)
		require.EqualValues(t, 2, rows[0].ReportEvidenceVersion)
		require.Equal(t, 1, rows[0].TrafficCount)
	}).Return(nil).Once()
	metadata.EXPECT().WithExport(mock.Anything, []int64{5}, mock.Anything).RunAndReturn(func(_ context.Context, _ []int64, copy func([]db.FindingEvidenceExport) error) error {
		locked = true
		defer func() { locked = false }()
		return copy([]db.FindingEvidenceExport{{FindingID: 5, Report: "frozen", Traffic: &db.FindingTraffic{Version: 3, ReportVersion: 2, Bindings: []db.FindingTrafficBinding{{Snapshot: snap}}}}})
	}).Once()
	require.NoError(t, s.StageFindingsExport(t.Context(), rows, "stage", true))
}

func TestEvidenceCollectionHoldsMetadataLock(t *testing.T) {
	metadata := mockdb.NewMockEvidenceStore(t)
	now := time.Now()
	locked := false
	bodies := mockfinding.NewMockStore(t)
	s := &findingEvidence{metadata: metadata, bodies: bodies}
	bodies.EXPECT().Collect(now, map[string]bool{"live": true}).Run(func(time.Time, map[string]bool) {
		require.True(t, locked)
	}).Return(nil).Once()
	metadata.EXPECT().Collect(mock.Anything, now, mock.Anything).RunAndReturn(func(_ context.Context, _ time.Time, collect func(map[string]bool) error) error {
		locked = true
		defer func() { locked = false }()
		return collect(map[string]bool{"live": true})
	}).Once()
	require.NoError(t, s.Collect(t.Context(), now))
}
