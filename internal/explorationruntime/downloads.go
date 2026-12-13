// Package explorationruntime owns live activity fan-out, the per-application
// exploration environment and open downloads.
package explorationruntime

import (
	"context"
	"io"
	"sync"
)

type Downloads interface {
	Open(context.Context, io.ReadSeekCloser, func()) uint64
	Read(context.Context, uint64, int) ([]byte, error)
	Seek(context.Context, uint64, int64, int) (int64, error)
	Close(uint64)
}
type download struct {
	mu      sync.Mutex
	file    io.ReadSeekCloser
	cleanup func()
	stop    func() bool
}
type downloads struct {
	mu    sync.Mutex
	next  uint64
	files map[uint64]*download
}

var shared = &downloads{files: map[uint64]*download{}}

func Get() Downloads { return shared }
func (d *downloads) Open(ctx context.Context, file io.ReadSeekCloser, cleanup func()) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	id := d.next
	entry := &download{file: file, cleanup: cleanup}
	d.files[id] = entry
	entry.stop = context.AfterFunc(ctx, func() { d.Close(id) })
	return id
}

func (d *downloads) lookup(id uint64) *download { d.mu.Lock(); defer d.mu.Unlock(); return d.files[id] }
func (d *downloads) Read(ctx context.Context, id uint64, size int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entry := d.lookup(id)
	if entry == nil {
		return nil, io.EOF
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.file == nil {
		return nil, io.EOF
	}
	if size < 0 {
		size = 0
	}
	buf := make([]byte, min(size, 32*1024))
	n, err := entry.file.Read(buf)
	return buf[:n], err
}

func (d *downloads) Seek(ctx context.Context, id uint64, offset int64, whence int) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	entry := d.lookup(id)
	if entry == nil {
		return 0, io.ErrClosedPipe
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.file == nil {
		return 0, io.ErrClosedPipe
	}
	return entry.file.Seek(offset, whence)
}

func (d *downloads) Close(id uint64) {
	d.mu.Lock()
	entry := d.files[id]
	delete(d.files, id)
	d.mu.Unlock()
	if entry == nil {
		return
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	entry.stop()
	_ = entry.file.Close()
	entry.file = nil
	if entry.cleanup != nil {
		entry.cleanup()
	}
}
