package trafficruntime

import (
	"github.com/Autumn-27/artex/common/dto"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	"github.com/Autumn-27/artex/traffic"
)

// AgentProxy borrows the existing recorder and live settings. Read address
// and CA from the same snapshot so a capture toggle cannot split the pair.
type AgentProxy struct {
	Settings *settingsruntime.State
	Recorder *traffic.Traffic
}

func (p AgentProxy) Snapshot() (address, caCert string) {
	return p.snapshot(p.Settings.RuntimeSnapshot())
}

func (p AgentProxy) State() dto.TrafficState {
	state := p.Settings.RuntimeSnapshot()
	address, _ := p.snapshot(state)
	return dto.TrafficState{Enabled: state.TrafficCapture, Proxy: address}
}

func (p AgentProxy) snapshot(state dto.SettingsState) (address, caCert string) {
	if state.TrafficCapture && p.Recorder != nil {
		return p.Recorder.ProxyAddr(), p.Recorder.CACertPath()
	}
	return state.GlobalProxy, ""
}

// SetUpstreamProxy leaves the published settings intact if the recorder rejects a change.
func (p AgentProxy) SetUpstreamProxy(address string) error {
	if p.Recorder == nil {
		return nil
	}
	return p.Recorder.SetUpstreamProxy(address)
}
