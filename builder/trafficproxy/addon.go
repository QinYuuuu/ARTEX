package trafficproxy

import (
	"fmt"
	"strings"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// Exchange borrows body bytes from a completed flow for the duration of
// the synchronous record callback.
type Exchange struct {
	Host, Method, URL, EscapedPath string
	Status                         int
	ReqHead, RespHead              string
	ReqType, RespType              string
	ReqBody, RespBody              []byte
}

// sink is the go-mitmproxy addon that records completed exchanges.
type sink struct {
	mproxy.BaseAddon
	t      *proxy
	record func(Exchange)
}

func (s *sink) Response(f *mproxy.Flow) {
	if f == nil || f.Request == nil || f.Request.URL == nil || f.Response == nil {
		return
	}
	req, resp := f.Request, f.Response
	s.record(Exchange{
		Host: req.URL.Hostname(), Method: req.Method, URL: req.URL.String(), EscapedPath: req.URL.EscapedPath(),
		Status:   resp.StatusCode,
		ReqHead:  fmt.Sprintf("%s %s %s\n%s", req.Method, req.URL.RequestURI(), req.Proto, requestHeaderLines(req)),
		RespHead: fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, headerLines(resp.Header)),
		ReqType:  req.Header.Get("Content-Type"), RespType: resp.Header.Get("Content-Type"),
		ReqBody: req.Body, RespBody: resp.Body,
	})
}

// RequestError fires when a request through an established MITM tunnel fails. If
// the failure looks proxy/protocol-caused (h2 quirks, HEAD-with-body, protocol
// errors) — not a plain target-unreachable error — we flag the host for
// transparent passthrough so future requests to it succeed instead of dying.
func (s *sink) RequestError(f *mproxy.Flow, err error) { s.t.maybePassthrough(f, err) }

func headerLines(h map[string][]string) string {
	var b strings.Builder
	for k, vs := range h {
		for _, v := range vs {
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(v)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// requestHeaderLines restores the HTTP Host header, which net/http stores on
// Request.Host rather than in Header. Keeping it in request.http makes the raw
// capture complete and directly replayable.
func requestHeaderLines(req *mproxy.Request) string {
	headers := req.Header.Clone()
	headers.Del("Host")
	host := req.URL.Host
	if raw := req.Raw(); raw != nil && strings.TrimSpace(raw.Host) != "" {
		host = raw.Host
	}
	var b strings.Builder
	if host = strings.TrimSpace(host); host != "" {
		b.WriteString("Host: ")
		b.WriteString(host)
		b.WriteByte('\n')
	}
	b.WriteString(headerLines(headers))
	return b.String()
}
