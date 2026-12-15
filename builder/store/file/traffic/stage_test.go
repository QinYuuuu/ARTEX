package traffic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRollbackConflictKeepsJournalForRetry(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	host := filepath.Join(dir, "host_8080")
	other := filepath.Join(dir, "other")
	require.NoError(t, os.Mkdir(host, 0o755))
	require.NoError(t, os.Mkdir(other, 0o755))
	stage, err := s.StageHosts([]string{"host:8080", "other", "other"}, nil)
	require.NoError(t, err)
	require.NoDirExists(t, host)
	require.NoDirExists(t, other)
	require.NoError(t, os.WriteFile(host, []byte("conflict"), 0o600))
	require.ErrorContains(t, stage.Rollback(), "restore destination already exists")
	require.DirExists(t, other)
	require.FileExists(t, host)
	pending, err := s.PendingStages()
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, os.Remove(host))
	require.NoError(t, pending[0].Stage.Rollback())
	require.DirExists(t, host)
	require.DirExists(t, other)
	pending, err = s.PendingStages()
	require.NoError(t, err)
	require.Empty(t, pending)
}

func TestStageAllKeepsInternalDirectories(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	for _, name := range []string{"_ca", "_index", "_blobs", "_delete_staging", "orphan"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o755))
	}
	for _, name := range []string{".", "..", "_index", "_blobs", "_delete_staging", "_ca"} {
		_, err := s.StageHosts([]string{name}, nil)
		require.Error(t, err)
	}
	trees, err := s.AllHostTrees()
	require.NoError(t, err)
	require.Equal(t, []string{"orphan"}, trees)
	stage, err := s.StageAll(trees)
	require.NoError(t, err)
	require.NoError(t, stage.Commit())
	require.NoError(t, stage.Commit())
	require.NoDirExists(t, filepath.Join(dir, "orphan"))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 4)
	empty, err := s.StageHosts([]string{"missing"}, nil)
	require.NoError(t, err)
	require.Nil(t, empty)
}
