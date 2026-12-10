// Package logruntime owns the process log ring, subscriptions, and persistence worker.
package logruntime

import (
	"context"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// Reader exposes log values without transferring ownership of mutable runtime state.
type Reader interface {
	Recent(int64, int) dto.LogPage
	Open(int64) dto.LogStream
	Next(context.Context, uint64) (dto.LogLine, error)
	Close(uint64)
}

type subscription struct {
	lines  chan dto.LogLine
	cursor int64
}

type sink struct {
	mu     sync.Mutex
	ring   []dto.LogLine
	cap    int
	seq    int64
	nextID uint64
	subs   map[uint64]*subscription
	out    io.Writer
	dbOnce sync.Once
	dbCh   chan dto.LogLine
}

var shared = &sink{cap: 3000, subs: map[uint64]*subscription{}, out: os.Stderr}
var _ Reader = (*sink)(nil)

func Get() Reader { return shared }

func StartCapture() { log.SetOutput(shared) }

// StartPersistence is called by the existing database lifecycle owner, never by
// a Handler or Component constructor. Its stop waits before that owner closes the pool.
func StartPersistence(ctx context.Context, pg *db.DB) func() {
	return shared.startPersistence(ctx, db.NewLogStoreWithDB(pg))
}

func (s *sink) startPersistence(parent context.Context, store db.LogStore) func() {
	stop := func() {}
	if store == nil {
		return stop
	}
	s.dbOnce.Do(func() {
		ctx, cancel := context.WithCancel(parent)
		done := make(chan struct{})
		stop = func() { cancel(); <-done }
		ch := make(chan dto.LogLine, 2000)
		s.mu.Lock()
		s.dbCh = ch
		s.mu.Unlock()
		if logs, err := store.Recent(ctx, 100); err == nil && len(logs) > 0 {
			s.mu.Lock()
			restored := make([]dto.LogLine, 0, len(logs))
			for _, l := range logs {
				s.seq++
				restored = append(restored, dto.LogLine{Seq: s.seq, DBID: l.ID, TS: l.CreatedAt.Format(time.RFC3339), Level: l.Level, Tag: l.Tag, Text: l.Text})
			}
			s.ring = append(restored, s.ring...)
			if len(s.ring) > s.cap {
				s.ring = s.ring[len(s.ring)-s.cap:]
			}
			s.mu.Unlock()
		}
		go func() {
			defer close(done)
			defer func() { s.mu.Lock(); s.dbCh = nil; s.mu.Unlock() }()
			for {
				if ctx.Err() != nil {
					return
				}
				select {
				case <-ctx.Done():
					return
				case line := <-ch:
					id, err := store.Append(ctx, line.Level, line.Tag, line.Text)
					if err != nil {
						if ctx.Err() == nil {
							_, _ = os.Stderr.Write([]byte("[logsink] db write: " + err.Error() + "\n"))
						}
						continue
					}
					s.mu.Lock()
					for i := range s.ring {
						if s.ring[i].Seq == line.Seq {
							s.ring[i].DBID = id
							break
						}
					}
					s.mu.Unlock()
				}
			}
		}()
	})
	return stop
}

func (s *sink) Write(p []byte) (int, error) {
	_, _ = s.out.Write(p)
	line := strings.TrimRight(string(p), "\n")
	if strings.TrimSpace(line) != "" {
		s.add(parseLog(line))
	}
	return len(p), nil
}

func (s *sink) add(line dto.LogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	line.Seq = s.seq
	s.ring = append(s.ring, line)
	if len(s.ring) > s.cap {
		s.ring = s.ring[len(s.ring)-s.cap:]
	}
	if s.dbCh != nil {
		select {
		case s.dbCh <- line:
		default:
		}
	}
	// Send and unsubscribe/close share the same lock. All sends are nonblocking.
	for _, sub := range s.subs {
		select {
		case sub.lines <- line:
		default:
		}
	}
}

func (s *sink) Recent(since int64, limit int) dto.LogPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recent(since, limit)
}

func (s *sink) recent(since int64, limit int) dto.LogPage {
	page := dto.LogPage{Cursor: s.seq}
	if limit <= 0 || limit > s.cap {
		limit = s.cap
	}
	for _, line := range s.ring {
		if line.Seq > since {
			page.Items = append(page.Items, line)
		}
	}
	if len(page.Items) > limit {
		page.Items = page.Items[len(page.Items)-limit:]
	}
	return page
}

func (s *sink) Open(since int64) dto.LogStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	page := s.recent(since, 1000)
	cursor := max(since, page.Cursor)
	s.subs[s.nextID] = &subscription{lines: make(chan dto.LogLine, 256), cursor: cursor}
	return dto.LogStream{ID: s.nextID, Items: page.Items, Cursor: page.Cursor}
}

func (s *sink) Next(ctx context.Context, id uint64) (dto.LogLine, error) {
	s.mu.Lock()
	sub := s.subs[id]
	s.mu.Unlock()
	if sub == nil {
		return dto.LogLine{}, io.EOF
	}
	for {
		if err := ctx.Err(); err != nil {
			return dto.LogLine{}, err
		}
		select {
		case <-ctx.Done():
			return dto.LogLine{}, ctx.Err()
		case line, ok := <-sub.lines:
			if !ok {
				return dto.LogLine{}, io.EOF
			}
			s.mu.Lock()
			fresh := line.Seq > sub.cursor
			if fresh {
				sub.cursor = line.Seq
			}
			s.mu.Unlock()
			if fresh {
				return line, nil
			}
		}
	}
}

func (s *sink) Close(id uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub := s.subs[id]; sub != nil {
		delete(s.subs, id)
		close(sub.lines)
	}
}

// parseLog pulls a level + [tag] out of a standard-logger line; the timestamp is
// the capture time (RFC3339).
func parseLog(line string) dto.LogLine {
	msg := line
	// strip the "2006/01/02 15:04:05" LstdFlags prefix if present
	if len(msg) >= 20 && msg[4] == '/' && msg[7] == '/' && msg[10] == ' ' {
		msg = strings.TrimSpace(msg[19:])
	}
	tag := ""
	if strings.HasPrefix(msg, "[") {
		if i := strings.IndexByte(msg, ']'); i > 1 {
			tag = msg[1:i]
		}
	}
	return dto.LogLine{TS: time.Now().Format(time.RFC3339), Level: levelOf(msg), Tag: tag, Text: msg}
}

func levelOf(msg string) string {
	low := strings.ToLower(msg)
	for _, k := range []string{"fatal", "panic", "error", "err:", "失败", "丢弃", "拒绝", "✕", "不可达"} {
		if strings.Contains(low, k) {
			return "error"
		}
	}
	for _, k := range []string{"warn", "disabled", "禁用", "skip", "stopped", "⚠", "重试"} {
		if strings.Contains(low, k) {
			return "warn"
		}
	}
	return "info"
}
