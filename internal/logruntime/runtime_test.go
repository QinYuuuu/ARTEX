package logruntime

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func newSink(capacity int) *sink {
	return &sink{cap: capacity, subs: map[uint64]*subscription{}, out: io.Discard}
}

func TestRecentAndParsing(t *testing.T) {
	s := newSink(3)
	require.Nil(t, s.Recent(0, 500).Items)
	for _, line := range []string{"ignored", "2026/12/10 12:00:00 [pg] error: down\n", "[worker] 重试\n", "[task] running\n"} {
		_, err := s.Write([]byte(line))
		require.NoError(t, err)
	}
	_, _ = s.Write([]byte(" \n"))
	page := s.Recent(0, 0)
	require.Equal(t, int64(4), page.Cursor)
	require.Len(t, page.Items, 3)
	require.Equal(t, "error", page.Items[0].Level)
	require.Equal(t, "pg", page.Items[0].Tag)
	require.Equal(t, "[pg] error: down", page.Items[0].Text)
	require.Equal(t, "warn", page.Items[1].Level)
	require.Equal(t, "info", page.Items[2].Level)
	require.Len(t, s.Recent(0, 1).Items, 1)
	require.Len(t, s.Recent(0, -1).Items, 3)
	require.Nil(t, s.Recent(4, 10).Items)
	_, err := time.Parse(time.RFC3339, page.Items[0].TS)
	require.NoError(t, err)
}

func TestReplayTailCancellationAndClose(t *testing.T) {
	s := newSink(3000)
	for range 1100 {
		s.add(dto.LogLine{Text: "history"})
	}
	stream := s.Open(0)
	require.Len(t, stream.Items, 1000)
	require.Equal(t, int64(101), stream.Items[0].Seq)
	s.add(dto.LogLine{Text: "live"})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	line, err := s.Next(ctx, stream.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1101), line.Seq)
	timeout, stop := context.WithCancel(t.Context())
	stop()
	_, err = s.Next(timeout, stream.ID)
	require.ErrorIs(t, err, context.Canceled)
	s.Close(stream.ID)
	s.Close(stream.ID)
	_, err = s.Next(ctx, stream.ID)
	require.ErrorIs(t, err, io.EOF)
	require.Empty(t, s.subs)
	// A future cursor must suppress live lines until that cursor is passed.
	future := s.Open(1102)
	defer s.Close(future.ID)
	s.add(dto.LogLine{})
	s.add(dto.LogLine{})
	line, err = s.Next(ctx, future.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1103), line.Seq)
}

func TestConcurrentPublishAndUnsubscribe(t *testing.T) {
	s := newSink(3000)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 1000 {
				s.add(dto.LogLine{Text: "event"})
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			for range 1000 {
				sub := s.Open(0)
				s.Close(sub.ID)
			}
		})
	}
	wg.Wait()
	require.Empty(t, s.subs)
	require.Equal(t, int64(4000), s.Recent(0, 1).Cursor)
	// A stalled subscriber must not block logging once its queue fills.
	sub := s.Open(0)
	for range 300 {
		s.add(dto.LogLine{})
	}
	require.Len(t, s.subs[sub.ID].lines, 256)
	s.Close(sub.ID)
}

func TestPersistenceRestoreAndStop(t *testing.T) {
	s := newSink(3000)
	s.add(dto.LogLine{Text: "startup"})
	store := mocks.NewMockLogStore(t)
	store.EXPECT().Recent(mock.Anything, 100).Return([]*db.DBLog{{ID: 8, Text: "restored", Level: "warn", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}, nil).Once()
	writing := make(chan struct{})
	cancelled := make(chan struct{})
	store.EXPECT().Append(mock.Anything, "info", "pg", "written").Return(int64(9), nil).Once()
	store.EXPECT().Append(mock.Anything, "info", "pg", "blocking").RunAndReturn(func(ctx context.Context, _, _, _ string) (int64, error) {
		close(writing)
		<-ctx.Done()
		close(cancelled)
		return 0, ctx.Err()
	}).Once()
	// Starting before a store is available must leave initialization retryable.
	s.startPersistence(t.Context(), nil)()
	stop := s.startPersistence(t.Context(), store)
	// Repeated startup must not restore or create a second writer.
	s.startPersistence(t.Context(), store)()
	page := s.Recent(0, 10)
	require.Equal(t, "restored", page.Items[0].Text)
	require.Equal(t, "startup", page.Items[1].Text)
	require.Equal(t, int64(8), page.Items[0].DBID)
	s.add(dto.LogLine{Level: "info", Tag: "pg", Text: "written"})
	s.add(dto.LogLine{Level: "info", Tag: "pg", Text: "blocking"})
	select {
	case <-writing:
	case <-time.After(time.Second):
		t.Fatal("writer did not start")
	}
	page = s.Recent(0, 10)
	require.Equal(t, int64(9), page.Items[2].DBID)
	stop()
	stop()
	select {
	case <-cancelled:
	default:
		t.Fatal("stop returned before writer exit")
	}
	s.mu.Lock()
	require.Nil(t, s.dbCh)
	s.mu.Unlock()
}
