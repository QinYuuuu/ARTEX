package trafficruntime

import (
	"testing"

	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/Autumn-27/artex/traffic"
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
	proxy.Recorder = &traffic.Traffic{}
	check(proxy.Recorder.ProxyAddr(), proxy.Recorder.CACertPath())
	state.PublishGlobalProxy("http://second.invalid")
	check(proxy.Recorder.ProxyAddr(), proxy.Recorder.CACertPath())
	state.PublishTraffic(false)
	check("http://second.invalid", "")
}
