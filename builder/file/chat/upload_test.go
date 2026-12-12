package chat

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSaveUploadPreservesExistingFilesAndSource(t *testing.T) {
	for _, name := range []string{"report.txt", "archive.tar.gz", "README"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(t.TempDir(), "part")
			require.NoError(t, os.WriteFile(source, []byte("new"), 0600))
			first, err := New().SaveUpload(dir, name, source)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(dir, name), first)
			content, err := os.ReadFile(first)
			require.NoError(t, err)
			require.Equal(t, "new", string(content))
			ext := filepath.Ext(name)
			stem := name[:len(name)-len(ext)]
			for _, existing := range []string{name, stem + "-1" + ext} {
				require.NoError(t, os.WriteFile(filepath.Join(dir, existing), []byte("old"), 0600))
			}
			dest, err := New().SaveUpload(dir, name, source)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(dir, stem+"-2"+ext), dest)
			for path, want := range map[string]string{
				dest: "new", source: "new",
				filepath.Join(dir, name): "old", filepath.Join(dir, stem+"-1"+ext): "old",
			} {
				content, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, want, string(content))
			}
		})
	}
}

func TestSaveUploadFailures(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(t.TempDir(), "part")
	dest, err := New().SaveUpload(dir, "report.txt", source)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Empty(t, dest)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "a missing source must not create a destination")

	require.NoError(t, os.WriteFile(source, []byte("hello"), 0600))
	dest, err = New().SaveUpload(filepath.Join(dir, "missing"), "report.txt", source)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Empty(t, dest)
	content, err := os.ReadFile(source)
	require.NoError(t, err)
	require.Equal(t, "hello", string(content))
}
