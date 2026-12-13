// Package settings forwards runtime effects to their existing lifecycle owners.
// It owns no mutable settings, locks or background loops.
package settings

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type Runtime interface {
	TrafficChanged()
	ApplyGlobalProxy(string) error
	InvalidateProfiles()
	Rebuild() error
	ReconcileConcurrency()
}

type Bindings struct {
	TrafficChangedFunc       func()
	ApplyGlobalProxyFunc     func(string) error
	InvalidateProfilesFunc   func()
	RebuildFunc              func() error
	ReconcileConcurrencyFunc func()
}

func (b Bindings) TrafficChanged()                     { b.TrafficChangedFunc() }
func (b Bindings) ApplyGlobalProxy(proxy string) error { return b.ApplyGlobalProxyFunc(proxy) }
func (b Bindings) InvalidateProfiles()                 { b.InvalidateProfilesFunc() }
func (b Bindings) Rebuild() error                      { return b.RebuildFunc() }
func (b Bindings) ReconcileConcurrency()               { b.ReconcileConcurrencyFunc() }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("settings runtime ID is required")
	}
	if b.TrafficChangedFunc == nil || b.ApplyGlobalProxyFunc == nil || b.InvalidateProfilesFunc == nil || b.RebuildFunc == nil || b.ReconcileConcurrencyFunc == nil {
		return nil, errors.New("settings bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("settings runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("settings runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("settings runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
