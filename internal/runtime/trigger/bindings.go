package trigger

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

var (
	errNilContext   = errors.New("trigger lifecycle context is required")
	errNilAdmission = errors.New("trigger admission is required")
)

type binding struct{ state *State }

var bindings sync.Map

// Bind publishes the existing queue owner without initializing or resetting any
// runs. Constructors only look it up.
func Bind(cfg *config.Config, state *State) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("trigger runtime ID is required")
	}
	if state == nil {
		return nil, errors.New("trigger state is required")
	}
	id, value := cfg.RuntimeID, &binding{state: state}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("trigger state is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

// Lookup borrows the published queue owner without changing its lifecycle.
func Lookup(cfg *config.Config) (*State, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("trigger runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("trigger runtime is not initialized")
	}
	return value.(*binding).state, nil
}
