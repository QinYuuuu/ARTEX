package traffic

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	mocksqlite "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/database/sqlite"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/file/traffic"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func requireKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}
func TestListPreservesQueryAndPartialFailures(t *testing.T) {
	store := mocksqlite.NewMockExchangeStore(t)
	proxy := mockruntime.NewMockTrafficProxy(t)
	proxy.EXPECT().State().Return(dto.TrafficState{Proxy: "upstream"}).Once()
	proxy.EXPECT().State().Return(dto.TrafficState{Enabled: true, Proxy: "capture"}).Once()
	s := &service{exchanges: store, proxy: proxy}
	q := dto.TrafficQuery{Host: "example", Method: "post", Query: "text", Body: "body", Path: "path", Status: "4xx", RespMin: -1, RespMax: 100, Sort: "resp_len", Order: "asc", Page: -2, Size: 999}
	filter := sqlite.PageQuery{Host: q.Host, Method: q.Method, Query: q.Query, Body: q.Body, Path: q.Path, Status: q.Status, RespMin: q.RespMin, RespMax: q.RespMax, Sort: q.Sort, Order: q.Order}
	store.EXPECT().Page(filter, -2, 999).Return([]sqlite.ExchangeMeta{{ID: "flow", TS: 1, Host: "example", Method: "POST", URL: "https://example/path", Status: 404, ContentType: "text/plain", RespLen: 50}}, 7, nil).Once()
	store.EXPECT().Count().Return(12, nil).Once()
	out := s.List(t.Context(), q)
	require.True(t, out.Available)
	require.False(t, out.Enabled)
	require.Equal(t, "upstream", out.Proxy)
	require.Equal(t, -2, out.Page)
	require.Equal(t, 999, out.Size)
	require.Equal(t, 7, out.Total)
	require.Equal(t, 12, out.Count)
	require.Equal(t, time.Unix(1, 0).Format(time.RFC3339), out.Exchanges[0].TS)
	store.EXPECT().Page(filter, -2, 999).Return(nil, 3, errors.New("page failed")).Once()
	store.EXPECT().Count().Return(0, errors.New("count failed")).Once()
	out = s.List(t.Context(), q)
	require.True(t, out.Enabled)
	require.Equal(t, "capture", out.Proxy)
	require.Equal(t, 3, out.Total)
	require.NotNil(t, out.Exchanges)
	require.Empty(t, out.Exchanges)
}
func TestDisabledAndHostNullContracts(t *testing.T) {
	s := &service{}
	out := s.List(t.Context(), dto.TrafficQuery{})
	require.False(t, out.Available)
	require.NotNil(t, out.Exchanges)
	hosts, err := s.Hosts(t.Context())
	require.NoError(t, err)
	require.NotNil(t, hosts)
	_, err = s.DeleteHost(t.Context(), "")
	requireKind(t, err, apperrors.NotFound)
	_, err = s.DeleteHosts(t.Context(), nil)
	requireKind(t, err, apperrors.NotFound)
	_, err = s.DeleteAll(t.Context())
	requireKind(t, err, apperrors.NotFound)
	_, err = s.Exchange(t.Context(), "")
	requireKind(t, err, apperrors.NotFound)
	_, err = s.OpenBlob(t.Context(), "")
	requireKind(t, err, apperrors.NotFound)
	store := mocksqlite.NewMockExchangeStore(t)
	s.exchanges = store
	store.EXPECT().Hosts().Return(nil, nil).Once()
	hosts, err = s.Hosts(t.Context())
	require.NoError(t, err)
	require.Nil(t, hosts)
	store.EXPECT().Hosts().Return([]sqlite.HostCount{{Host: "x", Count: 2}}, nil).Once()
	hosts, err = s.Hosts(t.Context())
	require.NoError(t, err)
	require.Equal(t, []dto.TrafficHost{{Host: "x", Count: 2}}, hosts)
}
func TestDeletionRulesAndFailurePropagation(t *testing.T) {
	store := mockruntime.NewMockTrafficRecorder(t)
	s := &service{exchanges: mocksqlite.NewMockExchangeStore(t), recorder: store}
	_, err := s.DeleteHost(t.Context(), "  ")
	requireKind(t, err, apperrors.Invalid)
	_, err = s.DeleteHosts(t.Context(), []string{" ", ""})
	requireKind(t, err, apperrors.Invalid)
	store.EXPECT().DeleteHost("example.com").Return(int64(2), nil).Once()
	n, err := s.DeleteHost(t.Context(), " example.com ")
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
	store.EXPECT().DeleteHostsExact([]string{"api.example.com", "api.example.com"}).Return(int64(1), nil).Once()
	n, err = s.DeleteHosts(t.Context(), []string{" api.example.com ", " ", "api.example.com"})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	failure := errors.New("stage failed")
	store.EXPECT().DeleteAll().Return(int64(3), int64(20), failure).Once()
	result, err := s.DeleteAll(t.Context())
	require.ErrorIs(t, err, failure)
	require.Equal(t, int64(3), result.Deleted)
	require.Equal(t, int64(20), result.Reclaimed)
}

type fakeDownloads struct{ file io.ReadCloser }

func (d *fakeDownloads) Open(_ context.Context, r io.ReadCloser) uint64 { d.file = r; return 4 }
func (d *fakeDownloads) Read(context.Context, uint64) ([]byte, error)   { return io.ReadAll(d.file) }
func (d *fakeDownloads) Close(uint64)                                   { _ = d.file.Close() }
func TestExchangeUsesRecorder(t *testing.T) {
	recorder := mockruntime.NewMockTrafficRecorder(t)
	s := &service{exchanges: mocksqlite.NewMockExchangeStore(t), recorder: recorder}
	want := dto.TrafficDetail{Request: "request", Response: "response"}
	recorder.EXPECT().Exchange(t.Context(), "flow").Return(want, nil).Once()
	got, err := s.Exchange(t.Context(), "flow")
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestBlobErrorContracts(t *testing.T) {
	downloads := &fakeDownloads{}
	files := mockfiles.NewMockStore(t)
	s := &service{exchanges: mocksqlite.NewMockExchangeStore(t), files: files, downloads: downloads}
	_, err := s.OpenBlob(t.Context(), " ")
	requireKind(t, err, apperrors.Invalid)
	files.EXPECT().OpenBlob("invalid").Return(nil, int64(0), errors.New("bad hash")).Once()
	_, err = s.OpenBlob(t.Context(), " invalid ")
	requireKind(t, err, apperrors.NotFound)
	body := io.NopCloser(strings.NewReader("contents"))
	files.EXPECT().OpenBlob("ABC").Return(body, int64(8), nil).Once()
	blob, err := s.OpenBlob(t.Context(), " ABC ")
	require.NoError(t, err)
	require.Equal(t, dto.TrafficBlob{ID: 4, Hash: "ABC", Size: 8}, blob)
	data, err := s.ReadBlob(t.Context(), blob.ID)
	require.NoError(t, err)
	require.Equal(t, "contents", string(data))
	s.CloseBlob(blob.ID)
}
