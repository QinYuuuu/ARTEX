package conversation

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type binding struct{ state *State }

var bindings sync.Map

// Bind publishes existing state without initializing or resetting any runs.
func Bind(cfg *config.Config, state *State) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("conversation runtime ID is required")
	}
	if state == nil {
		return nil, errors.New("conversation state is required")
	}
	id, value := cfg.RuntimeID, &binding{state: state}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("conversation state is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

func Lookup(cfg *config.Config) (*State, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("conversation runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("conversation state is not initialized")
	}
	return value.(*binding).state, nil
}
