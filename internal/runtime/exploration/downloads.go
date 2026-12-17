package exploration

import (
	"context"
	"io"
	"os"
	"sync"
)

type download struct {
	mu   sync.Mutex
	file io.ReadSeekCloser
	dir  string
	stop func() bool
}

type downloads struct {
	mu    sync.Mutex
	next  uint64
	files map[uint64]*download
}

var shared = &downloads{files: map[uint64]*download{}}

func Get() Downloads { return shared }

func (d *downloads) addLocked(entry *download) uint64 {
	d.next++
	d.files[d.next] = entry
	return d.next
}

func (d *downloads) Open(ctx context.Context, file io.ReadSeekCloser) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry := &download{file: file}
	id := d.addLocked(entry)
	entry.stop = context.AfterFunc(ctx, func() { d.Close(id) })
	return id
}

func (d *downloads) BeginExport() (uint64, string, error) {
	dir, err := os.MkdirTemp("", "artex-finding-export-")
	if err != nil {
		return 0, "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addLocked(&download{dir: dir}), dir, nil
}

func (d *downloads) OpenExport(ctx context.Context, id uint64, name string) (int64, error) {
	entry := d.lookup(id)
	if entry == nil {
		return 0, io.ErrClosedPipe
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.dir == "" || entry.file != nil {
		return 0, os.ErrInvalid
	}
	file, err := os.OpenInRoot(entry.dir, name)
	if err != nil {
		return 0, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return 0, err
	}
	entry.file = file
	entry.stop = context.AfterFunc(ctx, func() { d.Close(id) })
	return info.Size(), nil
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
	if entry.file != nil {
		entry.stop()
		_ = entry.file.Close()
		entry.file = nil
	}
	if entry.dir != "" {
		_ = os.RemoveAll(entry.dir)
		entry.dir = ""
	}
}
