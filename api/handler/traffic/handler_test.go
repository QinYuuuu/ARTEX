package traffic

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestListQueryAndEnvelopes(t *testing.T) {
	for _, tc := range []struct {
		query     string
		want      dto.TrafficQuery
		available bool
	}{
		{"", dto.TrafficQuery{Page: 0, Size: 100, RespMin: -1, RespMax: -1}, false},
		{"?page=bad&size=oops&resp_min=bad&resp_max=999999999999999999999", dto.TrafficQuery{Size: 100, RespMin: -1, RespMax: -1}, true},
		{"?host=example&method=post&q=text&body=body&path=/a&status=4xx&sort=status&order=asc&page=-1&size=0&resp_min=0&resp_max=7", dto.TrafficQuery{Host: "example", Method: "post", Query: "text", Body: "body", Path: "/a", Status: "4xx", Sort: "status", Order: "asc", Page: -1, Size: 0, RespMin: 0, RespMax: 7}, true},
	} {
		c := mocks.NewMockTraffic(t)
		h := &Handler{traffic: c}
		c.EXPECT().List(mock.Anything, tc.want).Return(dto.TrafficPage{Available: tc.available, Page: tc.want.Page, Size: tc.want.Size, Exchanges: []dto.TrafficExchange{}}).Once()
		w := httptest.NewRecorder()
		h.List(w, httptest.NewRequest("GET", "/"+tc.query, nil))
		require.Equal(t, 200, w.Code)
		if !tc.available {
			require.JSONEq(t, `{"enabled":false,"exchanges":[]}`, w.Body.String())
		} else {
			require.Contains(t, w.Body.String(), `"exchanges":[]`)
			require.Contains(t, w.Body.String(), `"count":0`)
		}
	}
}
func TestBatchDecodeOrdering(t *testing.T) {
	for _, tc := range []struct {
		body     string
		disabled bool
		status   int
	}{
		{"{", true, 404}, {"{", false, 400}, {"", false, 400}, {`{"hosts":[" a ",""]} {}`, false, 200},
	} {
		c := mocks.NewMockTraffic(t)
		h := &Handler{traffic: c}
		var err error
		if tc.disabled {
			err = apperrors.New(apperrors.NotFound, "traffic disabled")
		}
		c.EXPECT().Ready(mock.Anything).Return(err).Once()
		if tc.status == 200 {
			c.EXPECT().DeleteHosts(mock.Anything, []string{" a ", ""}).Return(int64(2), nil).Once()
		}
		w := httptest.NewRecorder()
		h.DeleteHosts(w, httptest.NewRequest("DELETE", "/", strings.NewReader(tc.body)))
		require.Equal(t, tc.status, w.Code)
		if tc.status == 400 {
			require.JSONEq(t, `{"error":"invalid body"}`, w.Body.String())
		}
		if tc.status == 200 {
			require.JSONEq(t, `{"deleted":2}`, w.Body.String())
		}
	}
}
func TestHostsNullAndErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{nil, 200}, {errors.New("db failed"), 500}, {apperrors.New(apperrors.Invalid, "missing"), 400}, {apperrors.New(apperrors.NotFound, "disabled"), 404},
	} {
		c := mocks.NewMockTraffic(t)
		h := &Handler{traffic: c}
		c.EXPECT().Hosts(mock.Anything).Return(nil, tc.err).Once()
		w := httptest.NewRecorder()
		h.Hosts(w, httptest.NewRequest("GET", "/", nil))
		require.Equal(t, tc.status, w.Code)
		if tc.err == nil {
			require.JSONEq(t, `{"hosts":null}`, w.Body.String())
		} else {
			require.Contains(t, w.Body.String(), tc.err.Error())
		}
	}
}
func TestBlobHeadersChunksAndCleanup(t *testing.T) {
	c := mocks.NewMockTraffic(t)
	h := &Handler{traffic: c}
	c.EXPECT().OpenBlob(mock.Anything, " ABC ").Return(dto.TrafficBlob{ID: 7, Hash: "ABC", Size: 6}, nil).Once()
	first := c.EXPECT().ReadBlob(mock.Anything, uint64(7)).Return([]byte("abc"), nil).Once()
	c.EXPECT().ReadBlob(mock.Anything, uint64(7)).Return([]byte("def"), io.EOF).Once().NotBefore(first)
	c.EXPECT().CloseBlob(uint64(7)).Once()
	w := httptest.NewRecorder()
	h.Blob(w, httptest.NewRequest("GET", "/?hash=%20ABC%20", nil))
	require.Equal(t, "abcdef", w.Body.String())
	require.Equal(t, "6", w.Header().Get("Content-Length"))
	require.Equal(t, "application/octet-stream", w.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="ABC.bin"`, w.Header().Get("Content-Disposition"))
}

type brokenWriter struct{ header http.Header }

func (w *brokenWriter) Header() http.Header       { return w.header }
func (w *brokenWriter) WriteHeader(int)           {}
func (w *brokenWriter) Write([]byte) (int, error) { return 0, errors.New("disconnected") }
func TestBlobDisconnectAndLookupError(t *testing.T) {
	c := mocks.NewMockTraffic(t)
	h := &Handler{traffic: c}
	c.EXPECT().OpenBlob(mock.Anything, "hash").Return(dto.TrafficBlob{ID: 9, Hash: "hash", Size: 3}, nil).Once()
	c.EXPECT().ReadBlob(mock.Anything, uint64(9)).Return([]byte("abc"), nil).Once()
	c.EXPECT().CloseBlob(uint64(9)).Once()
	h.Blob(&brokenWriter{header: http.Header{}}, httptest.NewRequest("GET", "/?hash=hash", nil))
	c.EXPECT().OpenBlob(mock.Anything, "").Return(dto.TrafficBlob{}, apperrors.New(apperrors.Invalid, "missing hash")).Once()
	w := httptest.NewRecorder()
	h.Blob(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, 400, w.Code)
	require.Empty(t, w.Header().Get("Content-Length"))
	require.JSONEq(t, `{"error":"missing hash"}`, w.Body.String())
}
