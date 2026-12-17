package taskarchive

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveRestoreRecoveryWithMocks(t *testing.T) {
	for _, lookupFails := range []bool{false, true} {
		name := "completed restore retains installed files"
		if lookupFails {
			name = "lookup failure retains recovery journal"
		}
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			extracted := filepath.Join(Root(dataDir), ".restore", "11-test")
			source := filepath.Join(extracted, "files", "tasks", "42", "evidence.txt")
			require.NoError(t, os.MkdirAll(filepath.Dir(source), 0o700))
			require.NoError(t, os.WriteFile(source, []byte("evidence"), 0o600))
			_, err := InstallFiles(dataDir, extracted, "42", 11)
			require.NoError(t, err)

			archives := mockdb.NewMockTaskArchiveStore(t)
			tasks := mockdb.NewMockTaskStore(t)
			archives.EXPECT().IsTaskArchiveRestored(int64(11)).Return(false, db.ErrTaskArchiveNotFound).Once()
			var lookupErr error
			if lookupFails {
				lookupErr = errors.New("task lookup failed")
				tasks.EXPECT().GetTask(int64(42)).Return(nil, lookupErr).Once()
			} else {
				tasks.EXPECT().GetTask(int64(42)).Return(&db.Task{ID: 42}, nil).Once()
			}
			require.ErrorIs(t, New(dataDir).RecoverRestoreStages(archives, tasks), lookupErr)
			content, err := os.ReadFile(filepath.Join(dataDir, "tasks", "42", "evidence.txt"))
			require.NoError(t, err)
			require.Equal(t, "evidence", string(content))
			journal := filepath.Join(extracted, "restore-journal.json")
			if lookupFails {
				require.FileExists(t, journal)
			} else {
				require.NoDirExists(t, extracted)
			}
		})
	}
}
