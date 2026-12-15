package traffic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestArchiveValidatesAndInstallsBlobs(t *testing.T) {
	src, dst := New(t.TempDir()), New(t.TempDir())
	dir := filepath.Join(t.TempDir(), "traffic")
	data := []byte("archived body")
	hash, err := src.WriteBlob(data)
	require.NoError(t, err)
	require.NoError(t, src.PrepareArchive(dir))
	require.NoError(t, src.ExportBlobs(dir, []string{hash}))
	require.NoError(t, dst.ImportBlobs(dir, []string{hash}))
	require.NoError(t, dst.ImportBlobs(dir, []string{hash}))
	require.Error(t, dst.ImportBlobs(dir, []string{"../other"}))
	require.Error(t, src.ExportBlobs(dir, []string{"../other"}))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blobs", hash+".bin"), []byte("corrupted"), 0o600))
	require.ErrorContains(t, dst.ImportBlobs(dir, []string{hash}), "checksum mismatch")
	got, _, err := dst.ReadBlobRange(hash, 0, 0)
	require.NoError(t, err)
	require.Equal(t, data, got)
}

func TestArchiveManifestPreservesBytes(t *testing.T) {
	s := New(t.TempDir())
	dir := filepath.Join(t.TempDir(), "traffic")
	_, err := s.ReadManifest(dir)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, s.PrepareArchive(dir))
	require.DirExists(t, filepath.Join(dir, "blobs"))
	raw := []byte(`{"version":1,"exchanges":[],"blobs":null}`)
	require.NoError(t, s.WriteManifest(dir, raw))
	require.FileExists(t, filepath.Join(dir, "traffic.json"))
	got, err := s.ReadManifest(dir)
	require.NoError(t, err)
	require.Equal(t, raw, got)
}
