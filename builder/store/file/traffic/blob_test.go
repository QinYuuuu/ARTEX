package traffic

import (
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBlobLayoutsAndRanges(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	data := []byte("traffic body")
	hash, err := s.WriteBlob(data)
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(data)), hash)
	bucket := filepath.Join(dir, "_blobs", "sha256", hash[:2])
	path := filepath.Join(bucket, hash+".bin")
	original, err := os.Stat(path)
	require.NoError(t, err)
	again, err := s.WriteBlob(data)
	require.NoError(t, err)
	require.Equal(t, hash, again)
	duplicate, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(original, duplicate))

	for _, tc := range []struct {
		offset, length int64
		want           string
	}{
		{-1, 3, "tra"}, {8, math.MaxInt64, "body"}, {8, 0, "body"}, {12, 3, ""},
	} {
		b, total, err := s.ReadBlobRange(hash, tc.offset, tc.length)
		require.NoError(t, err)
		require.EqualValues(t, len(data), total)
		require.Equal(t, tc.want, string(b))
	}
	legacy := filepath.Join(bucket, hash[2:4], hash+".bin")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o755))
	require.NoError(t, os.Rename(path, legacy))
	f, n, err := s.OpenBlob(" " + strings.ToUpper(hash) + " ")
	require.NoError(t, err)
	got, err := io.ReadAll(f)
	require.NoError(t, f.Close())
	require.NoError(t, err)
	require.EqualValues(t, len(data), n)
	require.Equal(t, data, got)
	for _, invalid := range []string{"../bad", strings.Repeat("a", 64)} {
		f, _, err := s.OpenBlob(invalid)
		require.Error(t, err)
		require.Nil(t, f)
	}
}
