package finding

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestBodyDurabilityCopiesAndIntegrity(t *testing.T) {
	root := t.TempDir()
	s := New(root)
	body := []byte("complete binary body\x00\xff")
	hash, err := s.WriteBody(bytes.NewReader(body), int64(len(body)), "")
	require.NoError(t, err)
	snapshot := db.TrafficEvidenceSnapshot{ReqHash: hash, RespHash: hash, ReqLen: int64(len(body)), RespLen: int64(len(body))}
	dest := t.TempDir()
	require.NoError(t, s.CopySnapshots([]db.TrafficEvidenceSnapshot{snapshot}, dest))
	original, err := hashPath(root, hash)
	require.NoError(t, err)
	copyPath, err := hashPath(dest, hash)
	require.NoError(t, err)
	before, err := os.Stat(original)
	require.NoError(t, err)
	after, err := os.Stat(copyPath)
	require.NoError(t, err)
	require.False(t, os.SameFile(before, after), "portable exports must own independent files")
	require.NoError(t, os.Remove(original))
	require.NoError(t, s.InstallSnapshots([]db.TrafficEvidenceSnapshot{snapshot}, dest))
	f, size, err := s.OpenBody(snapshot, "response")
	require.NoError(t, err)
	got, err := io.ReadAll(f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.EqualValues(t, len(body), size)
	require.Equal(t, body, got)
	require.NoError(t, os.WriteFile(original, bytes.Repeat([]byte("x"), len(body)), 0600))
	_, _, err = s.OpenBody(snapshot, "response")
	require.ErrorContains(t, err, "校验失败")
	_, err = s.WriteBody(bytes.NewReader(body), int64(len(body)), hash)
	require.ErrorContains(t, err, "校验失败")
}

func TestFailedBodyWritesLeaveNoPublishedFile(t *testing.T) {
	root := t.TempDir()
	s := New(root)
	for _, expected := range []struct {
		length int64
		hash   string
	}{{4, ""}, {3, strings.Repeat("0", 64)}} {
		_, err := s.WriteBody(strings.NewReader("abc"), expected.length, expected.hash)
		require.Error(t, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, ".staging"))
	require.NoError(t, err)
	require.Empty(t, entries)
	_, err = os.Stat(filepath.Join(root, "blobs"))
	require.True(t, os.IsNotExist(err))
	for _, hash := range []string{"../invalid", strings.Repeat("A", 64), strings.Repeat("z", 64)} {
		_, err := hashPath(root, hash)
		require.Error(t, err)
	}
}

func TestFileCollectionGraceAndLiveReferences(t *testing.T) {
	root := t.TempDir()
	s := New(root)
	hash, err := s.WriteBody(strings.NewReader("live"), 4, "")
	require.NoError(t, err)
	live, err := hashPath(root, hash)
	require.NoError(t, err)
	old := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(live, old, old))
	orphan := filepath.Join(root, ".staging", "abandoned")
	require.NoError(t, os.WriteFile(orphan, nil, 0600))
	require.NoError(t, os.Chtimes(orphan, old, old))
	recent := filepath.Join(root, ".staging", "recent")
	require.NoError(t, os.WriteFile(recent, nil, 0600))
	require.NoError(t, s.Collect(time.Now(), map[string]bool{hash: true}))
	_, err = os.Stat(live)
	require.NoError(t, err)
	_, err = os.Stat(recent)
	require.NoError(t, err)
	_, err = os.Stat(orphan)
	require.True(t, os.IsNotExist(err))
	// Restoring an existing body refreshes its grace period before metadata commits.
	_, err = s.WriteBody(strings.NewReader("live"), 4, hash)
	require.NoError(t, err)
	require.NoError(t, s.Collect(time.Now(), nil))
	_, err = os.Stat(live)
	require.NoError(t, err)
}
