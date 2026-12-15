package traffic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCollectBlobsKeepsIndexAndLiveLegacyReferences(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	indexed, err := s.WriteBlob([]byte("index"))
	require.NoError(t, err)
	live, err := s.WriteBlob([]byte("live"))
	require.NoError(t, err)
	stale, err := s.WriteBlob([]byte("stale"))
	require.NoError(t, err)
	for tree, hash := range map[string]string{"host": live, "_delete_staging": stale, "_index": stale} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, tree), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, tree, "response.http"), []byte("@blob sha256:"+hash), 0o600))
	}
	refs := map[string]struct{}{indexed: {}}
	require.NoError(t, s.LegacyBlobRefs(refs))
	require.Equal(t, map[string]struct{}{indexed: {}, live: {}}, refs)
	require.NoError(t, s.CollectBlobs(refs))
	for _, hash := range []string{indexed, live} {
		_, _, err := s.ReadBlobRange(hash, 0, 1)
		require.NoError(t, err)
	}
	require.NoDirExists(t, filepath.Join(dir, "_blobs", "sha256", stale[:2]))
}
