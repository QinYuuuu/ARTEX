package findingevidence

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/evidence"
	"github.com/stretchr/testify/require"
)

func TestPreviewRetainsUTF8BoundariesAndBinaryMarker(t *testing.T) {
	root := t.TempDir()
	store := evidence.New(nil, nil, root)
	save := func(content string) db.TrafficEvidenceSnapshot {
		sum := sha256.Sum256([]byte(content))
		hash := fmt.Sprintf("%x", sum)
		dir := filepath.Join(root, "blobs", hash[:2])
		require.NoError(t, os.MkdirAll(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, hash+".bin"), []byte(content), 0600))
		return db.TrafficEvidenceSnapshot{RespHash: hash, RespLen: int64(len(content))}
	}
	content := strings.Repeat("x", 8191) + "中文"
	snapshot := save(content)
	first, err := ReadPreview(store, snapshot, "response", 0, 8192)
	require.NoError(t, err)
	require.EqualValues(t, 8191, first.NextOffset)
	require.True(t, first.Truncated)
	require.False(t, first.Binary)
	next, err := ReadPreview(store, snapshot, "response", first.NextOffset, 8192)
	require.NoError(t, err)
	require.Equal(t, content, first.Content+next.Content)
	require.False(t, next.Truncated)
	binary, err := ReadPreview(store, save("a\x00b"), "response", 0, 8192)
	require.NoError(t, err)
	require.True(t, binary.Binary)
	_, err = ReadPreview(store, snapshot, "response", -1, 8192)
	require.ErrorContains(t, err, "不能为负数")
}
