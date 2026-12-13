package trafficruntime

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/Autumn-27/artex/traffic"
	"github.com/stretchr/testify/require"
)

func TestBindingsShareLiveSettingsAndReleaseIndependently(t *testing.T) {
	startup := &config.Config{RuntimeID: t.Name() + "/startup"}
	app := &config.Config{RuntimeID: t.Name() + "/app"}
	proxy := AgentProxy{Settings: &settingsruntime.State{}, Recorder: &traffic.Traffic{}}
	release, err := Bind(startup, proxy)
	require.NoError(t, err)
	t.Cleanup(release)
	stop, err := Bind(app, proxy)
	require.NoError(t, err)
	t.Cleanup(stop)
	_, err = Bind(app, proxy)
	require.ErrorContains(t, err, "already registered")
	for _, cfg := range []*config.Config{app, startup} {
		borrowed, err := Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, proxy.Recorder, borrowed.Recorder)
		require.Same(t, proxy.Settings, borrowed.Settings)
		proxy.Settings.PublishGlobalProxy("upstream")
		proxy.Settings.PublishTraffic(false)
		require.Equal(t, dto.TrafficState{Proxy: "upstream"}, borrowed.State())
		proxy.Settings.PublishTraffic(true)
		require.Equal(t, dto.TrafficState{Enabled: true, Proxy: proxy.Recorder.ProxyAddr()}, borrowed.State())
	}
	stop()
	_, err = Lookup(app)
	require.ErrorContains(t, err, "not initialized")
	_, err = Lookup(startup)
	require.NoError(t, err)

	disabled := AgentProxy{Settings: &settingsruntime.State{}}
	replacement, err := Bind(app, disabled)
	require.NoError(t, err)
	t.Cleanup(replacement)
	stop()
	got, err := Lookup(app)
	require.NoError(t, err)
	require.Nil(t, got.Recorder)
	require.NoError(t, got.SetUpstreamProxy("upstream"))
	_, err = Bind(nil, proxy)
	require.Error(t, err)
	_, err = Bind(&config.Config{RuntimeID: t.Name()}, AgentProxy{})
	require.Error(t, err)
	_, err = Lookup(&config.Config{})
	require.Error(t, err)
}
