// Package trafficruntime owns open traffic downloads until request cleanup.
package trafficruntime

import (
	"context"
	"io"
	"sync"
)

type Downloads interface {
	Open(context.Context, io.ReadCloser) uint64
	Read(context.Context, uint64) ([]byte, error)
	Close(uint64)
}

type download struct {
	mu   sync.Mutex
	file io.ReadCloser
	stop func() bool
}

type downloads struct {
	mu    sync.Mutex
	next  uint64
	files map[uint64]*download
}

var shared = &downloads{files: map[uint64]*download{}}

func Get() Downloads { return shared }

func (d *downloads) Open(ctx context.Context, file io.ReadCloser) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	id := d.next
	entry := &download{file: file}
	d.files[id] = entry
	entry.stop = context.AfterFunc(ctx, func() { d.Close(id) })
	return id
}

func (d *downloads) Read(ctx context.Context, id uint64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	entry := d.files[id]
	d.mu.Unlock()
	if entry == nil {
		return nil, io.EOF
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.file == nil {
		return nil, io.EOF
	}
	buf := make([]byte, 32*1024)
	n, err := entry.file.Read(buf)
	return buf[:n], err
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
}
