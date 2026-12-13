package trafficruntime

import (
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
	state := p.Settings.RuntimeSnapshot()
	if state.TrafficCapture && p.Recorder != nil {
		return p.Recorder.ProxyAddr(), p.Recorder.CACertPath()
	}
	return state.GlobalProxy, ""
}
