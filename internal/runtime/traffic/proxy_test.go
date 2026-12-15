package traffic

import (
	"testing"

	"github.com/Autumn-27/artex/builder/trafficproxy"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/stretchr/testify/require"
)

func TestAgentProxyFollowsPublishedSettings(t *testing.T) {
	state := &settingsruntime.State{}
	proxy := AgentProxy{Settings: state}
	check := func(addr, cert string) {
		t.Helper()
		gotAddr, gotCert := proxy.Snapshot()
		require.Equal(t, addr, gotAddr)
		require.Equal(t, cert, gotCert)
	}
	check("", "")
	state.PublishGlobalProxy("http://first.invalid")
	state.PublishTraffic(true)
	check("http://first.invalid", "")
	proxy.Listener = testListener{}
	check(proxy.Listener.ProxyAddr(), proxy.Listener.CACertPath())
	state.PublishGlobalProxy("http://second.invalid")
	check(proxy.Listener.ProxyAddr(), proxy.Listener.CACertPath())
	state.PublishTraffic(false)
	check("http://second.invalid", "")
}

type testListener struct{ trafficproxy.Proxy }

func (testListener) ProxyAddr() string  { return "http://test.invalid" }
func (testListener) CACertPath() string { return "test.pem" }
