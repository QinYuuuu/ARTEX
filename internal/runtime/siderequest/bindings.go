package siderequest

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

type runtimeEntry struct {
	state *State
	ctx   context.Context
}

// runtimeRegistry publishes state initialized by the application lifecycle.
type runtimeRegistry struct {
	mu      sync.RWMutex
	entries map[string]*runtimeEntry
}

var runtimes = &runtimeRegistry{entries: make(map[string]*runtimeEntry)}

// Bind publishes the application state once (nil means unavailable). Constructors only
// look them up; they never register dependencies or start background workers.
// The owner calls release before closing its resources, including after partial
// startup. Cancellation stops work through ctx without replacing that context
// or preventing access to other HTTP routes while shutdown is in progress.
func Bind(cfg *config.Config, ctx context.Context, state *State) (func(), error) {
	return runtimes.register(cfg, ctx, state)
}

func (r *runtimeRegistry) register(cfg *config.Config, ctx context.Context, state *State) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("side request runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("side request lifecycle context is required")
	}
	id := cfg.RuntimeID
	entry := &runtimeEntry{state: state, ctx: ctx}
	r.mu.Lock()
	if _, exists := r.entries[id]; exists {
		r.mu.Unlock()
		return nil, errors.New("side request runtime is already registered")
	}
	r.entries[id] = entry
	r.mu.Unlock()
	release := func() {
		r.mu.Lock()
		if r.entries[id] == entry {
			delete(r.entries, id)
		}
		r.mu.Unlock()
	}
	return release, nil
}

func (r *runtimeRegistry) lookup(cfg *config.Config) (*runtimeEntry, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("side request runtime ID is required")
	}
	r.mu.RLock()
	entry := r.entries[cfg.RuntimeID]
	r.mu.RUnlock()
	if entry == nil {
		return nil, errors.New("side request runtime is not initialized")
	}
	return entry, nil
}

// Lookup borrows the published state without changing its lifecycle.
func Lookup(cfg *config.Config) (Runtime, error) {
	entry, err := runtimes.lookup(cfg)
	if err != nil {
		return nil, err
	}
	if entry.state == nil {
		return nil, errors.New("side request runtime is unavailable")
	}
	return entry.state, nil
}

// Context returns the existing owner's context for HTTP stream shutdown.
func Context(cfg *config.Config) (context.Context, error) {
	entry, err := runtimes.lookup(cfg)
	if err != nil {
		return nil, err
	}
	return entry.ctx, nil
}
