package conversation

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

type binding struct {
	*State
	store     db.ConversationStore
	agents    db.AgentStore
	retests   db.FindingRetestStore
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
	id, value := cfg.RuntimeID, &binding{
		State: state, execution: execution, ctx: ctx,
		store: db.NewConversationStore(), agents: db.NewAgentStore(),
		retests: db.NewFindingRetestStore(),
	}
	if _, loaded := bindings.LoadOrStore(id, value); loaded {
		return nil, errors.New("conversation state is already registered")
	}
	return func() { bindings.CompareAndDelete(id, value) }, nil
}

func Lookup(cfg *config.Config) (Runtime, error) {
	b, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return b, nil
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
