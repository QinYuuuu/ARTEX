package exploration

import (
	"context"
	"os"
	"testing"
	"time"

	mockfinding "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/finding"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestEvidenceDownloadOpensBodyAfterBindingLockReleased(t *testing.T) {
	metadata := mockdb.NewMockEvidenceStore(t)
	bodies := mockfinding.NewMockStore(t)
	downloads := mockruntime.NewMockExplorationDownloads(t)
	s := &service{evidenceMetadata: metadata, evidenceBodies: bodies, downloads: downloads}
	binding := dto.FindingTrafficBinding{ID: 7, Snapshot: dto.TrafficEvidenceSnapshot{ID: "snapshot"}}
	locked := false
	metadata.EXPECT().WithBinding(t.Context(), int64(5), binding.ID, mock.Anything).RunAndReturn(
		func(_ context.Context, _, _ int64, read func(dto.FindingTrafficBinding) error) error {
			locked = true
			defer func() { locked = false }()
			return read(binding)
		}).Once()
	file, err := os.CreateTemp(t.TempDir(), "body")
	require.NoError(t, err)
	defer file.Close()
	bodies.EXPECT().OpenBody(binding.Snapshot, "response").Run(func(dto.TrafficEvidenceSnapshot, string) {
		require.False(t, locked)
	}).Return(file, 0, nil).Once()
	downloads.EXPECT().Open(t.Context(), file).Return(42).Once()

	got, err := s.FindingTrafficBinding(t.Context(), 5, binding.ID)
	require.NoError(t, err)
	require.Equal(t, binding, got)
	out, err := s.FindingTrafficDownload(t.Context(), got, "response")
	require.NoError(t, err)
	require.Equal(t, uint64(42), out.ID)
	require.Equal(t, "evidence-7-response.bin", out.Filename)
}

func TestEvidenceExportUsesFrozenMetadataAndCopiesUnderLock(t *testing.T) {
	metadata := mockdb.NewMockEvidenceStore(t)
	locked := false
	snap := db.TrafficEvidenceSnapshot{ID: "snapshot"}
	rows := []*db.DBFinding{{ID: 5, Report: "old", EvidenceVersion: 1}}
	bodies := mockfinding.NewMockStore(t)
	s := &service{evidenceMetadata: metadata, evidenceBodies: bodies}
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
	require.NoError(t, s.stageFindingsExport(t.Context(), rows, "stage", true))
}

func TestEvidenceCollectionHoldsMetadataLock(t *testing.T) {
	metadata := mockdb.NewMockEvidenceStore(t)
	now := time.Now()
	locked := false
	bodies := mockfinding.NewMockStore(t)
	s := &service{evidenceMetadata: metadata, evidenceBodies: bodies}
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
