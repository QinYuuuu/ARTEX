package taskruntime

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

// A distinct binding token prevents an old release from removing a later
// binding, even when that binding publishes the same registry again.
type binding struct{ registry *Registry }

var bindings sync.Map

// Bind publishes the owner's existing registry without creating or resetting it.
func Bind(cfg *config.Config, registry *Registry) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task runtime ID is required")
	}
	if registry == nil {
		return nil, errors.New("task runtime registry is required")
	}
	id, value := cfg.RuntimeID, &binding{registry: registry}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("task runtime is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

// Lookup resolves an initialized application registry. Unlike Get, it never
// falls back to the process registry when an application binding is missing.
func Lookup(cfg *config.Config) (*Registry, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("task runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("task runtime is not initialized")
	}
	return value.(*binding).registry, nil
}
