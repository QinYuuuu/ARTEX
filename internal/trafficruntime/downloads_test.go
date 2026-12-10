package trafficruntime

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type trackedReader struct {
	*bytes.Reader
	closed atomic.Int32
}

func (r *trackedReader) Close() error { r.closed.Add(1); return nil }
func TestBoundedReadAndClose(t *testing.T) {
	d := &downloads{files: map[uint64]*download{}}
	body := bytes.Repeat([]byte("x"), 100000)
	r := &trackedReader{Reader: bytes.NewReader(body)}
	id := d.Open(t.Context(), r)
	var got []byte
	for {
		part, err := d.Read(t.Context(), id)
		require.LessOrEqual(t, len(part), 32*1024)
		got = append(got, part...)
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.Equal(t, body, got)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { d.Close(id) })
	}
	wg.Wait()
	require.Equal(t, int32(1), r.closed.Load())
	require.Empty(t, d.files)
	_, err := d.Read(t.Context(), id)
	require.ErrorIs(t, err, io.EOF)
}
func TestRequestCancellationReleasesFile(t *testing.T) {
	d := &downloads{files: map[uint64]*download{}}
	for _, preCancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		if preCancelled {
			cancel()
		}
		r := &trackedReader{Reader: bytes.NewReader(nil)}
		id := d.Open(ctx, r)
		cancel()
		require.Eventually(t, func() bool { return r.closed.Load() == 1 }, time.Second, time.Millisecond)
		d.Close(id)
		require.Equal(t, int32(1), r.closed.Load())
		_, err := d.Read(ctx, id)
		require.ErrorIs(t, err, context.Canceled)
	}
}
