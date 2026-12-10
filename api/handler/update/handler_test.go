package update

import (
	"context"
	"errors"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestCheckForceAndResponseContract(t *testing.T) {
	for _, tc := range []struct {
		query string
		force bool
	}{
		{"", false}, {"?force=", false}, {"?force=1", true}, {"?force=0", true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/update/check"+tc.query, nil)
			service := mockcomponent.NewMockUpdate(t)
			service.EXPECT().Check(r.Context(), tc.force).Return(dto.UpdateCheckResult{
				Current: "dev", Mode: "binary", Error: "offline",
			}).Once()
			h := &Handler{updates: service}
			w := httptest.NewRecorder()
			h.Check(w, r)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, `{"current":"dev","mode":"binary","os":"","arch":"","has_backup":false,"repo":"","boot_notice":"","rolled_back":false,"error":"offline"}`, w.Body.String())
		})
	}
}

func TestApplyAndRollbackContracts(t *testing.T) {
	for _, operation := range []string{"apply", "rollback"} {
		for _, tc := range []struct {
			err    error
			status int
		}{
			{nil, 202}, {apperrors.New(apperrors.Invalid, "invalid"), 400},
			{apperrors.New(apperrors.Conflict, "busy"), 409},
			{apperrors.New(apperrors.Upstream, "offline"), 502},
			{apperrors.New(apperrors.Unavailable, "stopped"), 503},
			{errors.New("unexpected"), 500},
		} {
			t.Run(operation+http.StatusText(tc.status), func(t *testing.T) {
				c := mockcomponent.NewMockUpdate(t)
				h := &Handler{updates: c}
				r := httptest.NewRequest("POST", "/api/update/"+operation, nil)
				w := httptest.NewRecorder()
				if operation == "apply" {
					c.EXPECT().Apply(r.Context()).Return(dto.UpdateApplyResult{OK: true, Target: "v2.0.0"}, tc.err).Once()
					h.Apply(w, r)
				} else {
					c.EXPECT().Rollback(r.Context()).Return(tc.err).Once()
					h.Rollback(w, r)
				}
				require.Equal(t, tc.status, w.Code)
				require.Equal(t, "application/json", w.Header().Get("Content-Type"))
				if tc.err != nil {
					require.JSONEq(t, `{"error":"`+tc.err.Error()+`"}`, w.Body.String())
				} else if operation == "apply" {
					require.JSONEq(t, `{"ok":true,"target":"v2.0.0"}`, w.Body.String())
				} else {
					require.JSONEq(t, `{"ok":true}`, w.Body.String())
				}
			})
		}
	}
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
	c := mockcomponent.NewMockUpdate(t)
	h := &Handler{updates: c}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.EXPECT().OpenStream().Return(dto.UpdateStream{ID: 1, Current: dto.UpdateProgress{Phase: "idle", Percent: -1}}).Once()
	first := c.EXPECT().Next(mock.Anything, uint64(1)).Return(dto.UpdateProgress{Phase: "downloading", Percent: 50, Message: "live", Version: "v2.0.0"}, nil).Once()
	c.EXPECT().Next(mock.Anything, uint64(1)).RunAndReturn(func(ctx context.Context, _ uint64) (dto.UpdateProgress, error) {
		<-ctx.Done()
		return dto.UpdateProgress{}, ctx.Err()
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
	require.Contains(t, w.Body.String(), `data: {"phase":"idle","percent":-1,"message":""}`)
	require.Contains(t, w.Body.String(), `data: {"phase":"downloading","percent":50,"message":"live","version":"v2.0.0"}`)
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
	c := mockcomponent.NewMockUpdate(t)
	h := &Handler{updates: c}
	w := httptest.NewRecorder()
	h.Stream(struct{ http.ResponseWriter }{w}, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"error":"streaming unsupported"}`, w.Body.String())
	c.EXPECT().OpenStream().Return(dto.UpdateStream{ID: 4}).Once()
	c.EXPECT().CloseStream(uint64(4)).Once()
	h.Stream(&failedWriter{header: http.Header{}}, httptest.NewRequest("GET", "/", nil))
}
