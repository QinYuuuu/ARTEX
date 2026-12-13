package trafficruntime

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

var bindings sync.Map

// Bind borrows a recorder and the live settings for one application identity.
// A nil recorder means recording is unavailable. Only the owner closes it.
func Bind(cfg *config.Config, proxy AgentProxy) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("traffic runtime ID is required")
	}
	if proxy.Settings == nil {
		return nil, errors.New("traffic settings are required")
	}
	id := cfg.RuntimeID
	if _, loaded := bindings.LoadOrStore(id, &proxy); loaded {
		return nil, errors.New("traffic runtime is already registered")
	}
	return func() { bindings.CompareAndDelete(id, &proxy) }, nil
}

func Lookup(cfg *config.Config) (AgentProxy, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return AgentProxy{}, errors.New("traffic runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return AgentProxy{}, errors.New("traffic runtime is not initialized")
	}
	return *value.(*AgentProxy), nil
}
