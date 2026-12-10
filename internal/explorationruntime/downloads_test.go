package explorationruntime

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDownloadSeekCloseAndCancellation(t *testing.T) {
	d := &downloads{files: map[uint64]*download{}}
	path := filepath.Join(t.TempDir(), "export")
	require.NoError(t, os.WriteFile(path, []byte("abcdef"), 0600))
	open := func(ctx context.Context, counter *atomic.Int32) uint64 {
		file, err := os.Open(path)
		require.NoError(t, err)
		return d.Open(ctx, file, func() { counter.Add(1) })
	}
	var cleaned atomic.Int32
	id := open(t.Context(), &cleaned)
	b, err := d.Read(t.Context(), id, 2)
	require.NoError(t, err)
	require.Equal(t, "ab", string(b))
	off, err := d.Seek(t.Context(), id, -2, io.SeekEnd)
	require.NoError(t, err)
	require.EqualValues(t, 4, off)
	b, err = d.Read(t.Context(), id, 10)
	require.NoError(t, err)
	require.Equal(t, "ef", string(b))
	d.Close(id)
	d.Close(id)
	require.EqualValues(t, 1, cleaned.Load())
	_, err = d.Read(t.Context(), id, 1)
	require.ErrorIs(t, err, io.EOF)
	var canceled atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	id = open(ctx, &canceled)
	cancel()
	require.Eventually(t, func() bool { return canceled.Load() == 1 }, time.Second, time.Millisecond)
	d.Close(id)
	require.EqualValues(t, 1, canceled.Load())
}
