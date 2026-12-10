package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFileStoreLifecycle(t *testing.T) {
	root := t.TempDir()
	s := New()
	path := filepath.Join(root, "docs", "note.txt")
	require.NoError(t, s.Write(path, []byte("hello")))
	stamp := time.UnixMilli(1700000000123)
	require.NoError(t, os.Chtimes(path, stamp, stamp))
	info, err := s.Stat(path)
	require.NoError(t, err)
	require.Equal(t, Record{Name: "note.txt", Size: 5, MTime: stamp.UnixMilli()}, info)
	entries, err := s.List(filepath.Dir(path))
	require.NoError(t, err)
	require.Equal(t, []Record{info}, entries)
	// Reconstructing a Store leaves existing files untouched.
	data, err := New().Read(path)
	require.NoError(t, err)
	require.Equal(t, "hello", string(data))
	require.NoError(t, s.Write(path, []byte("x")))
	data, err = s.Read(path)
	require.NoError(t, err)
	require.Equal(t, "x", string(data))
	require.NoError(t, s.Mkdir(filepath.Join(root, "empty", "nested")))
	require.NoError(t, s.Remove(filepath.Join(root, "docs")))
	_, err = s.Stat(path)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestSaveUploadOverwritesAndPreservesEarlierFilesOnFailure(t *testing.T) {
	s := New()
	root := t.TempDir()
	source, dest := filepath.Join(root, "source"), filepath.Join(root, "dest")
	require.NoError(t, os.WriteFile(source, []byte("new"), 0o644))
	require.NoError(t, os.WriteFile(dest, []byte("long old contents"), 0o644))
	require.NoError(t, s.SaveUpload(source, dest))
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "new", string(data))
	require.Error(t, s.SaveUpload(source, root))
	data, err = os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "new", string(data))
	require.Error(t, s.SaveUpload(filepath.Join(root, "missing"), dest))
	data, err = os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "new", string(data))
	// Upload destinations do not implicitly create missing parent directories.
	require.Error(t, s.SaveUpload(source, filepath.Join(root, "missing", "file")))
}
