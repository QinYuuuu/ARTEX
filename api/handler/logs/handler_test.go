package logs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestQueryAndEmptyContracts(t *testing.T) {
	for _, tc := range []struct {
		query string
		since int64
		limit int
	}{
		{"", 0, 500}, {"?since=oops&limit=oops", 0, 500}, {"?since=-1&limit=0", -1, 0}, {"?since=999999999999999999999&limit=-1", 0, -1},
	} {
		c := mocks.NewMockLogs(t)
		h := &Handler{logs: c}
		c.EXPECT().Recent(mock.Anything, tc.since, tc.limit).Return(dto.LogPage{Cursor: 9}).Once()
		w := httptest.NewRecorder()
		h.Recent(w, httptest.NewRequest("GET", "/"+tc.query, nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"items":null,"cursor":9}`, w.Body.String())
	}
	for _, tc := range []struct {
		query  string
		before int64
		limit  int
	}{
		{"", 0, 200}, {"?before=7&limit=999", 7, 999}, {"?before=bad&limit=0", 0, 0}, {"?before=-1&limit=-1", -1, -1},
	} {
		c := mocks.NewMockLogs(t)
		h := &Handler{logs: c}
		c.EXPECT().History(mock.Anything, tc.before, tc.limit).Return(dto.LogHistory{Items: []dto.LogLine{}}, nil).Once()
		w := httptest.NewRecorder()
		h.History(w, httptest.NewRequest("GET", "/"+tc.query, nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"items":[],"has_more":false}`, w.Body.String())
	}
	c := mocks.NewMockLogs(t)
	h := &Handler{logs: c}
	c.EXPECT().History(mock.Anything, int64(0), 200).Return(dto.LogHistory{}, errors.New("db: failed")).Once()
	w := httptest.NewRecorder()
	h.History(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"error":"db: failed"}`, w.Body.String())
}

type flushRecorder struct {
	*httptest.ResponseRecorder
	afterFlush func()
}

func (w *flushRecorder) Flush() {
	w.ResponseRecorder.Flush()
	if w.afterFlush != nil {
		w.afterFlush()
	}
}

func TestStreamReplayLiveHeartbeatAndCleanup(t *testing.T) {
	c := mocks.NewMockLogs(t)
	h := &Handler{logs: c}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.EXPECT().OpenStream(mock.Anything, int64(7)).Return(dto.LogStream{ID: 1, Cursor: 8, Items: []dto.LogLine{{Seq: 8, DBID: 4, TS: "time", Level: "info", Tag: "pg", Text: "history"}}}).Once()
	first := c.EXPECT().Next(mock.Anything, uint64(1)).Return(dto.LogLine{Seq: 9, Text: "live"}, nil).Once()
	c.EXPECT().Next(mock.Anything, uint64(1)).RunAndReturn(func(ctx context.Context, _ uint64) (dto.LogLine, error) {
		<-ctx.Done()
		return dto.LogLine{}, ctx.Err()
	}).Once().NotBefore(first)
	c.EXPECT().CloseStream(uint64(1)).Once()
	w := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
	w.afterFlush = func() {
		if strings.Contains(w.Body.String(), ": ping\n\n") {
			cancel()
		}
	}
	r := httptest.NewRequest("GET", "/?since=7", nil).WithContext(ctx)
	r.Header.Set("Last-Event-ID", "999")
	h.stream(w, r, 5*time.Millisecond)
	require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
	require.Equal(t, "no-cache", w.Header().Get("Cache-Control"))
	require.Equal(t, "keep-alive", w.Header().Get("Connection"))
	require.Equal(t, "no", w.Header().Get("X-Accel-Buffering"))
	require.True(t, w.Flushed)
	require.Contains(t, w.Body.String(), "data: {\"seq\":8,\"db_id\":4")
	require.Contains(t, w.Body.String(), "data: {\"seq\":9")
	require.Contains(t, w.Body.String(), ": ping\n\n")
	require.NotContains(t, w.Body.String(), "event:")
	require.NotContains(t, w.Body.String(), "id:")
}

type failedWriter struct{ header http.Header }

func (w *failedWriter) Header() http.Header { return w.header }

func (w *failedWriter) WriteHeader(int) {}

func (w *failedWriter) Write([]byte) (int, error) { return 0, errors.New("disconnected") }

func (w *failedWriter) Flush() {}

func TestStreamFailureCleanup(t *testing.T) {
	c := mocks.NewMockLogs(t)
	h := &Handler{logs: c}
	w := httptest.NewRecorder()
	h.Stream(struct{ http.ResponseWriter }{w}, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"error":"streaming unsupported"}`, w.Body.String())
	c.EXPECT().OpenStream(mock.Anything, int64(0)).Return(dto.LogStream{ID: 4, Items: []dto.LogLine{{Seq: 1}}}).Once()
	c.EXPECT().CloseStream(uint64(4)).Once()
	h.Stream(&failedWriter{header: http.Header{}}, httptest.NewRequest("GET", "/", nil))
}
