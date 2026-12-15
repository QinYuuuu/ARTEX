package traffic

import (
	"errors"
	"io"
	"strings"
	"testing"

	mocksqlite "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/database/sqlite"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	"github.com/stretchr/testify/require"
)

type trackedBody struct {
	io.Reader
	closed bool
}

func (f *trackedBody) Close() error { f.closed = true; return nil }

func TestEvidenceReadsFullBlobUnderLockAndClosesOnFailure(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	bodies := mocksqlite.NewMockExchangeBodyStore(t)
	r := &recorder{files: files, bodies: bodies}
	row := sqlite.StoredExchange{HasBody: true, Exchange: sqlite.Exchange{ReqBody: []byte("request"), RespBody: []byte("preview"), RespBlob: "hash"}}
	bodies.EXPECT().Get(t.Context(), "one").Return(row, nil).Once()
	file := &trackedBody{Reader: strings.NewReader("complete body")}
	files.EXPECT().OpenBlob("hash").Return(file, 13, nil).Once()
	failure := errors.New("copy failed")
	err := r.ReadEvidence(t.Context(), []string{"one", "two"}, func(e EvidenceExchange) error {
		require.False(t, r.wmu.TryLock())
		require.False(t, file.closed)
		got, err := io.ReadAll(e.Response)
		require.NoError(t, err)
		require.Equal(t, "complete body", string(got))
		require.Equal(t, "hash", e.RespHash)
		return failure
	})
	require.ErrorIs(t, err, failure)
	require.True(t, file.closed)
	require.True(t, r.wmu.TryLock())
	r.wmu.Unlock()
}

func TestLegacyEvidenceSplitsHeadersAndClosesBothSides(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	bodies := mocksqlite.NewMockExchangeBodyStore(t)
	r := &recorder{files: files, bodies: bodies}
	bodies.EXPECT().Get(t.Context(), "one").Return(sqlite.StoredExchange{Path: "legacy"}, nil).Once()
	req := &trackedBody{Reader: strings.NewReader("GET / HTTP/1.1\r\n\r\nbody")}
	resp := &trackedBody{Reader: strings.NewReader("HTTP 200\n\nreply")}
	files.EXPECT().OpenLegacyRequest("legacy").Return(req, nil).Once()
	files.EXPECT().OpenLegacyResponse("legacy").Return(resp, nil).Once()
	require.NoError(t, r.ReadEvidence(t.Context(), []string{"one"}, func(e EvidenceExchange) error {
		require.Equal(t, "GET / HTTP/1.1\r\n", e.ReqHead)
		require.Equal(t, "HTTP 200\n", e.RespHead)
		data, err := io.ReadAll(e.Response)
		require.NoError(t, err)
		require.Equal(t, "reply", string(data))
		return nil
	}))
	require.True(t, req.closed && resp.closed)
}
