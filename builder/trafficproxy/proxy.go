// Package trafficproxy adapts completed HTTP exchanges for synchronous recording.
package trafficproxy

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// Proxy owns the listener and its per-instance routing state.
type Proxy interface {
	Start() error
	StopProxy() error
	ProxyAddr() string
	CACertPath() string
	SetUpstreamProxy(string) error
}

type proxy struct {
	dir, addr string
	listener  *mproxy.Proxy
	pass      sync.Map // hostname -> struct{}
	upstream  atomic.Pointer[url.URL]
}

func New(dir, addr string, record func(Exchange)) (Proxy, error) {
	t := &proxy{dir: dir, addr: addr}
	p, err := mproxy.NewProxy(&mproxy.Options{
		Addr:        addr,
		SslInsecure: true,
		CaRootPath:  filepath.Join(dir, "_ca"),
	})
	if err != nil {
		return nil, err
	}
	// Upstream selection. By default (no global egress proxy set) targets are
	// dialed DIRECTLY: go-mitmproxy's own default upstream uses
	// http.ProxyFromEnvironment, so an HTTP_PROXY/HTTPS_PROXY in the environment
	// (a VPN/system proxy) would make it forward target requests through that
	// external proxy — which can't reach the target → 502. Returning nil forces
	// a direct dial. When a global egress proxy IS configured (SetUpstreamProxy),
	// every captured request — intercepted AND transparently tunneled — is
	// forwarded through it instead, so no host leaks the real source IP.
	p.SetUpstreamProxy(func(*http.Request) (*url.URL, error) { return t.upstream.Load(), nil })
	// Fail-open: MITM every host by default, EXCEPT ones a prior request proved we
	// can't intercept without breaking (see maybePassthrough). Those are tunneled
	// transparently so the request still reaches the target instead of being killed.
	p.SetShouldInterceptRule(func(req *http.Request) bool {
		_, tunnel := t.pass.Load(hostOnly(req.Host))
		return !tunnel
	})
	p.AddAddon(&sink{t: t, record: record})
	t.listener = p
	return t, nil
}

// ProxyAddr returns the address workers should set as HTTP(S)_PROXY. A bare
// ":port" means "bind all interfaces" (legacy default), so map it to loopback.
func (t *proxy) ProxyAddr() string {
	if strings.HasPrefix(t.addr, ":") {
		return "http://127.0.0.1" + t.addr
	}
	return "http://" + t.addr
}

// CACertPath returns the PEM CA cert clients must trust to verify HTTPS through
// the MITM proxy (go-mitmproxy writes it here on first start).
func (t *proxy) CACertPath() string {
	return filepath.Join(t.dir, "_ca", "mitmproxy-ca-cert.pem")
}

// Start runs the proxy (blocking); run in a goroutine.
func (t *proxy) Start() error { return t.listener.Start() }

// StopProxy stops the listener while retaining the recording store for cleanup.
// The application closes storage after all users have left.
func (t *proxy) StopProxy() error { return t.listener.Close() }
