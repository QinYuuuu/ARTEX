package explorationruntime

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

// ChatAvailability reports whether a model is ready for one agent role and,
// when it is not, the user-facing reason. The model runtime implements it
// without exposing its agent cache or providers to this package.
type ChatAvailability interface {
	ChatAvailable(key string) bool
	ChatUnavailableReason() string
}

// Runtime is the per-application exploration environment. The application owns
// the lifecycle context, broadcaster and model readiness; this binding only
// borrows them so components need no callbacks for stopping or activity fan-out.
type Runtime struct {
	Context    context.Context
	Activities Stream
	Chat       ChatAvailability
}

type binding struct{ runtime Runtime }

var bindings sync.Map

// Bind publishes the application context, live activity stream and model
// readiness once. The stream may be nil while no engine exists; components then
// report it as unavailable and skip follow-up broadcasts instead of opening a
// second one.
func Bind(cfg *config.Config, ctx context.Context, activities Stream, chat ChatAvailability) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("exploration runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("exploration lifecycle context is required")
	}
	id, value := cfg.RuntimeID, &binding{runtime: Runtime{Context: ctx, Activities: activities, Chat: chat}}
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
