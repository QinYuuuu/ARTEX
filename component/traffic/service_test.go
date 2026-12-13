package traffic

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/traffic"
	trafficstore "github.com/Autumn-27/artex/builder/store/traffic"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/Autumn-27/artex/internal/trafficruntime"
	"github.com/stretchr/testify/require"
)

func requireKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}
func TestListPreservesQueryAndPartialFailures(t *testing.T) {
	store := mocks.NewMockStore(t)
	state := &settingsruntime.State{}
	state.PublishGlobalProxy("upstream")
	s := &service{store: store, runtime: trafficruntime.AgentProxy{Settings: state}}
	q := dto.TrafficQuery{Host: "example", Method: "post", Query: "text", Body: "body", Path: "path", Status: "4xx", RespMin: -1, RespMax: 100, Sort: "resp_len", Order: "asc", Page: -2, Size: 999}
	filter := trafficstore.PageQuery{Host: q.Host, Method: q.Method, Query: q.Query, Body: q.Body, Path: q.Path, Status: q.Status, RespMin: q.RespMin, RespMax: q.RespMax, Sort: q.Sort, Order: q.Order}
	store.EXPECT().Page(filter, -2, 999).Return([]trafficstore.Exchange{{ID: "flow", TS: 1, Host: "example", Method: "POST", URL: "https://example/path", Status: 404, ContentType: "text/plain", RespLen: 50}}, 7, nil).Once()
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
	store := mocks.NewMockStore(t)
	s.store = store
	store.EXPECT().Hosts().Return(nil, nil).Once()
	hosts, err = s.Hosts(t.Context())
	require.NoError(t, err)
	require.Nil(t, hosts)
	store.EXPECT().Hosts().Return([]trafficstore.Host{{Host: "x", Count: 2}}, nil).Once()
	hosts, err = s.Hosts(t.Context())
	require.NoError(t, err)
	require.Equal(t, []dto.TrafficHost{{Host: "x", Count: 2}}, hosts)
}
func TestDeletionRulesAndFailurePropagation(t *testing.T) {
	store := mocks.NewMockStore(t)
	s := &service{store: store}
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
	store := mocks.NewMockStore(t)
	downloads := &fakeDownloads{}
	s := &service{store: store, downloads: downloads}
	_, err := s.Exchange(t.Context(), "")
	requireKind(t, err, apperrors.Invalid)
	store.EXPECT().Get(" ").Return("", "", errors.New("missing exchange")).Once()
	_, err = s.Exchange(t.Context(), " ")
	requireKind(t, err, apperrors.NotFound)
	store.EXPECT().Get("flow").Return("request", "response", nil).Once()
	detail, err := s.Exchange(t.Context(), "flow")
	require.NoError(t, err)
	require.Equal(t, dto.TrafficDetail{Request: "request", Response: "response"}, detail)
	_, err = s.OpenBlob(t.Context(), " ")
	requireKind(t, err, apperrors.Invalid)
	store.EXPECT().Blob("invalid").Return(nil, int64(0), errors.New("bad hash")).Once()
	_, err = s.OpenBlob(t.Context(), " invalid ")
	requireKind(t, err, apperrors.NotFound)
	body := io.NopCloser(strings.NewReader("contents"))
	store.EXPECT().Blob("ABC").Return(body, int64(8), nil).Once()
	blob, err := s.OpenBlob(t.Context(), " ABC ")
	require.NoError(t, err)
	require.Equal(t, dto.TrafficBlob{ID: 4, Hash: "ABC", Size: 8}, blob)
	data, err := s.ReadBlob(t.Context(), blob.ID)
	require.NoError(t, err)
	require.Equal(t, "contents", string(data))
	s.CloseBlob(blob.ID)
}
