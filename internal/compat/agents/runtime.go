// Package agents forwards narrow operations to the existing runtime owner. It owns
// no provider cache, limiter, health state or background work. Remove this binding
// when the model runtime moves out of server.
package agents

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	InvalidateProfiles()
	RefreshAgents()
}
type Bindings struct {
	InvalidateProfilesFunc func()
	RefreshAgentsFunc      func()
}

func (b Bindings) InvalidateProfiles() { b.InvalidateProfilesFunc() }
func (b Bindings) RefreshAgents()      { b.RefreshAgentsFunc() }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("Agent runtime ID is required")
	}
	if b.InvalidateProfilesFunc == nil || b.RefreshAgentsFunc == nil {
		return nil, errors.New("Agent bindings are incomplete")
	}

	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("Agent runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}
func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("Agent runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("Agent runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
