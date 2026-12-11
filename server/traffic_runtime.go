package server

import (
	"github.com/Autumn-27/artex/common/dto"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/traffic"
)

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
