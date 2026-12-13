package conversation

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type binding struct {
	state     *State
	execution Execution
	ctx       context.Context
}

var bindings sync.Map

// Bind publishes the shared turn state, its live execution effects and the
// application context once. Constructors only look them up; they never
// initialize, reset or start background work.
func Bind(cfg *config.Config, ctx context.Context, state *State, execution Execution) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("conversation runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("conversation lifecycle context is required")
	}
	if state == nil {
		return nil, errors.New("conversation state is required")
	}
	if execution == nil {
		return nil, errors.New("conversation execution is required")
	}
	id, value := cfg.RuntimeID, &binding{state: state, execution: execution, ctx: ctx}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("conversation state is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

// Lookup borrows the published turn state without changing its lifecycle.
func Lookup(cfg *config.Config) (*State, error) {
	value, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return value.state, nil
}

// LookupExecution borrows the execution effects registered with the same state.
func LookupExecution(cfg *config.Config) (Execution, error) {
	value, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return value.execution, nil
}

// LookupContext borrows the application context registered with the same state.
func LookupContext(cfg *config.Config) (context.Context, error) {
	value, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return value.ctx, nil
}

func lookup(cfg *config.Config) (*binding, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("conversation runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("conversation runtime is not initialized")
	}
	return value.(*binding), nil
}
