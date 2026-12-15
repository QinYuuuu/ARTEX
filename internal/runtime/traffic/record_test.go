package traffic

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"

	mocksqlite "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/database/sqlite"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	"github.com/Autumn-27/artex/builder/trafficproxy"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestTruncateUTF8 guards the preview cut: never split a multi-byte rune.
func TestTruncateUTF8(t *testing.T) {
	s := "内网测试账号"
	for n := 0; n <= len(s); n++ {
		got := truncateUTF8([]byte(s), n)
		if !strings.HasPrefix(s, got) {
			t.Fatalf("n=%d 截断结果 %q 不是原串前缀", n, got)
		}
		if len(got) > n {
			t.Fatalf("n=%d 截断后 %d 字节，超出上限", n, len(got))
		}
	}
	if got := truncateUTF8([]byte("abc"), 10); got != "abc" {
		t.Fatalf("短于上限时应原样返回，得到 %q", got)
	}
}

// TestIsBinaryBody documents the classification: declared binary types, and the
// NUL backstop for anything mislabeled.
func TestIsBinaryBody(t *testing.T) {
	cases := []struct {
		ct   string
		body string
		want bool
	}{
		{"application/json", `{"a":1}`, false},
		{"text/html; charset=utf-8", "<html>", false},
		{"application/sql", "-- dump", false},
		{"", "plain text", false},
		{"image/png", "whatever", true},
		{"application/zip", "PK", true},
		{"APPLICATION/PDF", "%PDF", true},
		{"text/plain", "has\x00nul", true},
	}
	for _, c := range cases {
		if got := isBinaryBody(c.ct, []byte(c.body)); got != c.want {
			t.Errorf("isBinaryBody(%q, %q)=%v，应为 %v", c.ct, c.body, got, c.want)
		}
	}
}

func TestRecordUsesOriginalTextAndStoresOnlyPreview(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	index := mocksqlite.NewMockExchangeStore(t)
	r := &recorder{files: files, exchanges: index}
	body := []byte(strings.Repeat("x", maxInlineBody) + "tail")
	flow := trafficproxy.Exchange{Host: "example.test", URL: "http://example.test/path", EscapedPath: "/path", Method: "POST", Status: 201, ReqHead: "request", ReqBody: []byte("payload"), RespHead: "response", RespBody: body, RespType: "text/plain"}
	mock.InOrder(
		files.EXPECT().WriteBlob(mock.Anything).Run(func(data []byte) {
			require.Equal(t, body, data)
		}).Return("hash", nil).Once(),
		index.EXPECT().Record(mock.Anything, mock.Anything).Run(func(row sqlite.Exchange, indexed string) {
			require.False(t, r.wmu.TryLock())
			require.Equal(t, flow.URL, row.URL)
			require.Equal(t, flow.Host, row.Host)
			require.Equal(t, flow.ReqBody, row.ReqBody)
			require.Empty(t, row.ReqBlob)
			require.Equal(t, body[:blobPreview], row.RespBody)
			require.Equal(t, len(body), row.RespLen)
			require.Equal(t, "hash", row.RespBlob)
			require.Equal(t, flow.URL+"\nrequest\npayload\nresponse\n"+string(body), indexed)
		}).Return(nil).Once())
	r.record(flow)
}

func TestBinaryPreviewAndFailedSpill(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	r := &recorder{files: files}
	png := append([]byte{0x89, 0x50, 0x4e, 0x47}, bytes.Repeat([]byte("x"), maxInlineBody)...)
	files.EXPECT().WriteBlob(mock.Anything).Return("hash", nil).Once()
	result := r.spill(png, "image/png")
	require.Empty(t, result.index)
	require.Contains(t, string(result.inline), "binary image/png")
	require.Contains(t, string(result.inline), "magic=89504e47")
	text := bytes.Repeat([]byte("x"), maxIndexBody+1)
	files.EXPECT().WriteBlob(mock.Anything).Return("", errors.New("write failed")).Once()
	result = r.spill(text, "text/plain")
	require.Empty(t, result.hash)
	require.Len(t, result.index, maxIndexBody)
	require.Equal(t, text[:blobPreview], result.inline)
}

func TestRecordConcurrent(t *testing.T) {
	index := mocksqlite.NewMockExchangeStore(t)
	r := &recorder{exchanges: index}
	ids := map[string]bool{}
	const n = 50
	index.EXPECT().Record(mock.Anything, mock.Anything).Run(func(row sqlite.Exchange, _ string) {
		ids[row.ID] = true // record must serialize all writes
	}).Return(nil).Times(n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() { r.record(trafficproxy.Exchange{URL: "https://example.test/"}) })
	}
	wg.Wait()
	require.Len(t, ids, n)
}
