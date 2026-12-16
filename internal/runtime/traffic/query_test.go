package traffic

import (
	"errors"
	"os"
	"testing"

	mocksqlite "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/database/sqlite"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/file/traffic"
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

func TestExchangeErrorContracts(t *testing.T) {
	store := mocksqlite.NewMockExchangeBodyStore(t)
	files := mockfiles.NewMockStore(t)
	s := &recorder{exchanges: mocksqlite.NewMockExchangeStore(t), bodies: store, files: files}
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
}

func TestLegacyDetailToleratesMissingResponse(t *testing.T) {
	bodies := mocksqlite.NewMockExchangeBodyStore(t)
	files := mockfiles.NewMockStore(t)
	s := &recorder{exchanges: mocksqlite.NewMockExchangeStore(t), bodies: bodies, files: files}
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
	s := &recorder{exchanges: index, files: files}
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
