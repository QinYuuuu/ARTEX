package taskarchive

import (
	"context"
	"errors"
	"testing"

	mockfinding "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/finding"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestEvidenceRestoreHoldsMetadataLock(t *testing.T) {
	for _, outcome := range []string{"success", "tampered metadata", "file failure", "restore failure"} {
		t.Run(outcome, func(t *testing.T) {
			metadata := mockdb.NewMockEvidenceStore(t)
			locked := false
			installed, restored := false, false
			failure := errors.New("fixture failure")
			bodies := mockfinding.NewMockStore(t)
			s := &worker{metadata: metadata, bodies: bodies}
			metadata.EXPECT().WithLock(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, fn func() error) error {
				locked = true
				defer func() { locked = false }()
				return fn()
			}).Once()
			snap := db.TrafficEvidenceSnapshot{URL: "https://local.invalid/"}
			snap.ID = db.TrafficSnapshotID(snap)
			if outcome == "tampered metadata" {
				snap.URL = "changed"
			} else {
				var installErr error
				if outcome == "file failure" {
					installErr = failure
				}
				bodies.EXPECT().InstallSnapshots([]db.TrafficEvidenceSnapshot{snap}, "archive").Run(func([]db.TrafficEvidenceSnapshot, string) {
					require.True(t, locked)
					installed = true
				}).Return(installErr).Once()
			}
			err := s.withInstalledSnapshots(t.Context(), []db.TrafficEvidenceSnapshot{snap}, "archive", func() error {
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
}
