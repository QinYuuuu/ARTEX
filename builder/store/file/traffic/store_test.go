package traffic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrepareAndIndexFootprint(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "traffic")
	s := New(dir)
	require.NoError(t, s.Prepare())
	require.NoError(t, s.Prepare())
	require.DirExists(t, filepath.Join(dir, "_ca"))
	require.DirExists(t, filepath.Join(dir, "_blobs"))
	require.Zero(t, s.IndexBytes())
	index := filepath.Join(dir, "_index")
	require.NoError(t, os.Mkdir(index, 0o755))
	for name, data := range map[string]string{
		"index.sqlite":     "db",
		"index.sqlite-wal": "wal",
		"index.sqlite-shm": "shm",
		"other":            "ignored",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(index, name), []byte(data), 0o600))
	}
	require.Equal(t, int64(8), s.IndexBytes())
}
