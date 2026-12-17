package exploration

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDownloadClosesFileWithoutRemovingEvidence(t *testing.T) {
	d := &downloads{files: map[uint64]*download{}}
	path := filepath.Join(t.TempDir(), "evidence")
	require.NoError(t, os.WriteFile(path, []byte("abcdef"), 0600))
	file, err := os.Open(path)
	require.NoError(t, err)
	id := d.Open(t.Context(), file)
	d.Close(id)
	d.Close(id)
	_, err = file.Stat()
	require.ErrorIs(t, err, os.ErrClosed)
	require.FileExists(t, path)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	file, err = os.Open(path)
	require.NoError(t, err)
	id = d.Open(ctx, file)
	defer d.Close(id)
	cancel()
	require.Eventually(t, func() bool {
		_, err := file.Stat()
		return errors.Is(err, os.ErrClosed)
	}, time.Second, time.Millisecond)
	require.FileExists(t, path)
}

func TestExportSeekAndClose(t *testing.T) {
	d := &downloads{files: map[uint64]*download{}}
	id, dir, err := d.BeginExport()
	require.NoError(t, err)
	defer d.Close(id)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "export"), []byte("abcdef"), 0600))
	size, err := d.OpenExport(t.Context(), id, "export")
	require.NoError(t, err)
	require.EqualValues(t, 6, size)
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
	require.NoDirExists(t, dir)
	_, err = d.Read(t.Context(), id, 1)
	require.ErrorIs(t, err, io.EOF)
}

func TestExportCloseBeforeOpenRemovesPartialFiles(t *testing.T) {
	d := &downloads{files: map[uint64]*download{}}
	id, dir, err := d.BeginExport()
	require.NoError(t, err)
	defer d.Close(id)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "evidence"), 0700))
	_, err = d.OpenExport(t.Context(), id, "missing")
	require.ErrorIs(t, err, os.ErrNotExist)
	d.Close(id)
	require.NoDirExists(t, dir)
	_, err = d.OpenExport(t.Context(), id, "missing")
	require.ErrorIs(t, err, io.ErrClosedPipe)
}

func TestExportCancellationRemovesDirectory(t *testing.T) {
	d := &downloads{files: map[uint64]*download{}}
	id, dir, err := d.BeginExport()
	require.NoError(t, err)
	defer d.Close(id)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "export"), nil, 0600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = d.OpenExport(ctx, id, "export")
	require.NoError(t, err)
	cancel()
	require.Eventually(t, func() bool {
		_, err := os.Stat(dir)
		return errors.Is(err, os.ErrNotExist)
	}, time.Second, time.Millisecond)
	require.Nil(t, d.lookup(id))
}
