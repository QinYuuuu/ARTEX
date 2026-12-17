package exploration

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

// Runtime borrows the application's activity stream and model readiness.
type Runtime struct {
	Activities Stream
	Chat       ChatAvailability
}

type binding struct{ runtime Runtime }

var bindings sync.Map

// Bind publishes the activity stream and model readiness once per application.
// The stream may be nil while no engine exists.
func Bind(cfg *config.Config, activities Stream, chat ChatAvailability) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("exploration runtime ID is required")
	}
	id, value := cfg.RuntimeID, &binding{runtime: Runtime{Activities: activities, Chat: chat}}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("exploration runtime is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

// Lookup borrows the published environment without changing its lifecycle.
func Lookup(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return Runtime{}, errors.New("exploration runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return Runtime{}, errors.New("exploration runtime is not initialized")
	}
	return value.(*binding).runtime, nil
}
