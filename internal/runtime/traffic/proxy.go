package traffic

import (
	"github.com/Autumn-27/artex/builder/trafficproxy"
	"github.com/Autumn-27/artex/common/dto"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
)

// Proxy reports capture state and effective proxy settings and applies upstream changes.
type Proxy interface {
	Snapshot() (address, caCert string)
	State() dto.TrafficState
	SetUpstreamProxy(address string) error
}

// AgentProxy borrows the existing recorder and live settings. Read address
// and CA from the same snapshot so a capture toggle cannot split the pair.
type AgentProxy struct {
	Settings settingsruntime.State
	Listener trafficproxy.Proxy
	Recorder Recorder
}

var _ Proxy = AgentProxy{}

func (p AgentProxy) Snapshot() (address, caCert string) {
	return p.snapshot(p.Settings.RuntimeSnapshot())
}

func (p AgentProxy) State() dto.TrafficState {
	state := p.Settings.RuntimeSnapshot()
	address, _ := p.snapshot(state)
	return dto.TrafficState{Enabled: state.TrafficCapture, Proxy: address}
}

func (p AgentProxy) snapshot(state dto.SettingsState) (address, caCert string) {
	if state.TrafficCapture && p.Listener != nil {
		return p.Listener.ProxyAddr(), p.Listener.CACertPath()
	}
	return state.GlobalProxy, ""
}

// SetUpstreamProxy leaves the published settings intact if the proxy rejects a change.
func (p AgentProxy) SetUpstreamProxy(address string) error {
	if p.Listener == nil {
		return nil
	}
	return p.Listener.SetUpstreamProxy(address)
}
