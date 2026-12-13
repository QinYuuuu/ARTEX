package server

import (
	"github.com/Autumn-27/artex/common/dto"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/internal/trafficruntime"
	"github.com/Autumn-27/artex/traffic"
)

func (m *Manager) agentProxy() trafficruntime.AgentProxy {
	return trafficruntime.AgentProxy{Settings: &m.settingsState, Recorder: m.traffic}
}

func (m *Manager) trafficBindings() trafficcompat.Bindings {
	return trafficcompat.Bindings{
		SourceFunc: func() *traffic.Traffic {
			if m == nil {
				return nil
			}
			return m.Traffic()
		},
		StateFunc: func() dto.TrafficState {
			if m == nil {
				return dto.TrafficState{}
			}
			return dto.TrafficState{Enabled: m.TrafficEnabled(), Proxy: m.ProxyAddr()}
		},
	}
}

// applyGlobalProxy updates the transport after settings has published the value.
// A transport failure preserves that value and prevents the browser sync.
func (m *Manager) applyGlobalProxy(proxy string) error {
	if m.traffic != nil {
		if err := m.traffic.SetUpstreamProxy(proxy); err != nil {
			return err
		}
	}
	m.syncBrowserMCPProxy()
	return nil
}
