package trafficproxy

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
	"github.com/stretchr/testify/require"
)

func TestRequestHeaderLinesIncludesHost(t *testing.T) {
	req := &mproxy.Request{
		URL:    &url.URL{Host: "target.example:8443"},
		Header: http.Header{"Accept": []string{"application/json"}},
	}
	got := requestHeaderLines(req)
	if !strings.Contains(got, "Host: target.example:8443\n") {
		t.Fatalf("request headers missing Host: %q", got)
	}
	if !strings.Contains(got, "Accept: application/json\n") {
		t.Fatalf("request headers missing regular header: %q", got)
	}
}

func TestCompletedFlow(t *testing.T) {
	var got []Exchange
	s := sink{record: func(e Exchange) { got = append(got, e) }}
	s.Response(&mproxy.Flow{})
	u, err := url.Parse("https://example.test:8443/a%2Fb?q=1")
	if err != nil {
		t.Fatal(err)
	}
	f := &mproxy.Flow{Request: &mproxy.Request{URL: u, Method: "POST", Proto: "HTTP/1.1", Header: http.Header{"Host": {"ignored"}}, Body: []byte("data")}}
	s.Response(f)
	f.Response = &mproxy.Response{StatusCode: 201, Header: http.Header{"Content-Type": {"text/plain"}}, Body: []byte("reply")}
	s.Response(f)
	require.Equal(t, []Exchange{{
		Host: "example.test", Method: "POST", URL: u.String(), EscapedPath: "/a%2Fb", Status: 201,
		ReqHead:  "POST /a%2Fb?q=1 HTTP/1.1\nHost: example.test:8443\n",
		RespHead: "HTTP 201\nContent-Type: text/plain\n",
		ReqBody:  []byte("data"), RespBody: []byte("reply"), RespType: "text/plain",
	}}, got)
}
