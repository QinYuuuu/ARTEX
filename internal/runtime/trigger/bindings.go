package trigger

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/artex/internal/runtime/conversation"
)

var bindings sync.Map

// Bind publishes one queue after the application's conversation runtime is ready.
func Bind(cfg *config.Config, ctx context.Context, users lifecycle.Group) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("trigger runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("trigger lifecycle context is required")
	}
	if users == nil {
		return nil, errors.New("trigger admission is required")
	}
	turns, err := conversation.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return bind(cfg.RuntimeID, &state{
		ctx: ctx, admission: users, turns: turns, agents: make(map[string]*agentQueue),
	})
}

func bind(id string, queue *state) (func(), error) {
	if _, loaded := bindings.LoadOrStore(id, queue); loaded {
		return nil, errors.New("trigger state is already registered")
	}
	return func() { bindings.CompareAndDelete(id, queue) }, nil
}

// Lookup returns the published queue for submitting runs.
func Lookup(cfg *config.Config) (Queue, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("trigger runtime ID is required")
	}
	value, ok := bindings.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("trigger runtime is not initialized")
	}
	return value.(*state), nil
}
