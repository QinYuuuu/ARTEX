package traffic

import (
	"context"
	"errors"
	"io"
	"os"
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
func TestExchangeAndBlobErrorContracts(t *testing.T) {
	store := mocksqlite.NewMockExchangeBodyStore(t)
	downloads := &fakeDownloads{}
	files := mockfiles.NewMockStore(t)
	s := &service{exchanges: mocksqlite.NewMockExchangeStore(t), bodies: store, files: files, downloads: downloads}
	_, err := s.Exchange(t.Context(), "")
	requireKind(t, err, apperrors.Invalid)
	store.EXPECT().Get(t.Context(), " ").Return(sqlite.StoredExchange{}, errors.New("missing exchange")).Once()
	_, err = s.Exchange(t.Context(), " ")
	requireKind(t, err, apperrors.NotFound)
	store.EXPECT().Get(t.Context(), "flow").Return(sqlite.StoredExchange{HasBody: true, Exchange: sqlite.Exchange{
		ReqHead: "request", ReqBody: []byte("payload"), RespHead: "response", RespBody: []byte("preview"), RespBlob: "hash", RespLen: 10000,
	}}, nil).Once()
	detail, err := s.Exchange(t.Context(), "flow")
	require.NoError(t, err)
	require.Equal(t, dto.TrafficDetail{Request: "request\npayload", Response: "response\npreview\n…[truncated] @blob sha256:hash (len=10000)"}, detail)
	_, err = s.OpenBlob(t.Context(), " ")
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

func TestLegacyDetailToleratesMissingResponse(t *testing.T) {
	bodies := mocksqlite.NewMockExchangeBodyStore(t)
	files := mockfiles.NewMockStore(t)
	s := &service{exchanges: mocksqlite.NewMockExchangeStore(t), bodies: bodies, files: files}
	bodies.EXPECT().Get(t.Context(), "legacy").Return(sqlite.StoredExchange{Path: "old/tree"}, nil).Once()
	files.EXPECT().ReadLegacyRequest("old/tree").Return([]byte("legacy request"), nil).Once()
	files.EXPECT().ReadLegacyResponse("old/tree").Return(nil, os.ErrNotExist).Once()
	got, err := s.Exchange(t.Context(), "legacy")
	require.NoError(t, err)
	require.Equal(t, dto.TrafficDetail{Request: "legacy request"}, got)
	bodies.EXPECT().Get(t.Context(), "missing").Return(sqlite.StoredExchange{}, nil).Once()
	_, err = s.Exchange(t.Context(), "missing")
	requireKind(t, err, apperrors.NotFound)
}

func TestToolQueryLimits(t *testing.T) {
	index := mocksqlite.NewMockExchangeStore(t)
	files := mockfiles.NewMockStore(t)
	s := &service{exchanges: index, files: files}
	for _, host := range []string{" ", "host:0", "host:65536", "http://"} {
		_, err := s.Search(t.Context(), dto.TrafficSearch{Host: host})
		require.Error(t, err)
	}
	index.EXPECT().Query("example.com", "8080", "url", "text", 0, 3).Return([]sqlite.ExchangeMeta{{ID: "flow", Host: "example.com", URL: "url", Status: 201, Method: "POST", RespLen: 19}}, nil).Once()
	out, err := s.Search(t.Context(), dto.TrafficSearch{Host: "https://EXAMPLE.com:8080/path", Contains: "url", BodyContains: "text", Page: -1})
	require.NoError(t, err)
	require.Equal(t, []dto.TrafficMatch{{ID: "flow", URL: "url", Status: 201, Method: "POST", RespLen: 19}}, out)
	index.EXPECT().Query("example.com", "", "", "", 2, 10).Return(nil, nil).Once()
	_, err = s.Search(t.Context(), dto.TrafficSearch{Host: "example.com", Page: 2, Limit: 90})
	require.NoError(t, err)
	for _, length := range []int64{-1, 0, 3, 8193} {
		want := int64(8192)
		if length == 3 {
			want = 3
		}
		files.EXPECT().ReadBlobRange("hash", int64(5), want).Return([]byte("abc"), int64(8), nil).Once()
		got, err := s.BlobRange(t.Context(), "hash", 5, length)
		require.NoError(t, err)
		require.Equal(t, dto.TrafficChunk{Data: []byte("abc"), Total: 8}, got)
	}
}

func TestNormalizeSearchHost(t *testing.T) {
	for _, tc := range []struct {
		raw, host, port string
	}{
		{raw: "API.Example.com", host: "api.example.com"},
		{raw: "api.example.com:8088", host: "api.example.com", port: "8088"},
		{raw: "https://[2001:db8::1]:8443/path", host: "2001:db8::1", port: "8443"},
		{raw: "[2001:db8::1]", host: "2001:db8::1"},
	} {
		host, port, err := normalizeSearchHost(tc.raw)
		if err != nil {
			t.Fatalf("normalizeSearchHost(%q): %v", tc.raw, err)
		}
		if host != tc.host || port != tc.port {
			t.Fatalf("normalizeSearchHost(%q)=(%q,%q), want (%q,%q)", tc.raw, host, port, tc.host, tc.port)
		}
	}
}
