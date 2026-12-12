package chatruntime

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type binding struct {
	state     *State
	execution Execution
}

var bindings sync.Map

// Bind publishes the shared chat state and its live execution effects once.
func Bind(cfg *config.Config, state *State, execution Execution) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("chat runtime ID is required")
	}
	if state == nil {
		return nil, errors.New("chat state is required")
	}
	if execution == nil {
		return nil, errors.New("chat execution is required")
	}
	id, value := cfg.RuntimeID, &binding{state: state, execution: execution}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("chat state is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

func Lookup(cfg *config.Config) (*State, error) {
	value, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return value.state, nil
}

func LookupExecution(cfg *config.Config) (Execution, error) {
	value, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return value.execution, nil
}

func lookup(cfg *config.Config) (*binding, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("chat runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("chat runtime is not initialized")
	}
	return value.(*binding), nil
}
