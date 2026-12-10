// Package traffic forwards the existing recorder and live capture settings.
package traffic

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	legacy "github.com/Autumn-27/artex/traffic"
)

type Runtime interface {
	Source() *legacy.Traffic
	State() dto.TrafficState
}

type Bindings struct {
	SourceFunc func() *legacy.Traffic
	StateFunc  func() dto.TrafficState
}

func (b Bindings) Source() *legacy.Traffic { return b.SourceFunc() }

func (b Bindings) State() dto.TrafficState { return b.StateFunc() }

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("traffic runtime ID is required")
	}
	if b.SourceFunc == nil || b.StateFunc == nil {
		return nil, errors.New("traffic bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("traffic runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("traffic runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("traffic runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
