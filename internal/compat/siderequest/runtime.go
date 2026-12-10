package siderequest

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
)

type runtimeEntry struct {
	requests component.SideRequest
	ctx      context.Context
}

// runtimeRegistry publishes only the legacy side-request boundary. The Server
// remains the sole owner of its state, locks and workers. Different application
// instances never overwrite each other's bindings.
type runtimeRegistry struct {
	mu      sync.RWMutex
	entries map[string]*runtimeEntry
}

var runtimes = &runtimeRegistry{entries: make(map[string]*runtimeEntry)}

// Register publishes an initialized owner's bindings once. Constructors only
// look them up; they never register dependencies or start background workers.
// The owner calls release before closing its resources, including after partial
// startup. Cancellation stops work through ctx without replacing that context
// or preventing access to other HTTP routes while shutdown is in progress.
func Register(cfg *config.Config, ctx context.Context, bindings Bindings) (func(), error) {
	return runtimes.register(cfg, ctx, bindings)
}

func (r *runtimeRegistry) register(cfg *config.Config, ctx context.Context, bindings Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("side request runtime ID is required")
	}
	if ctx == nil {
		return nil, errors.New("side request lifecycle context is required")
	}
	if bindings.PrepareRequest == nil || bindings.ReadHistory == nil || bindings.SubmitRequest == nil ||
		bindings.ClearHistory == nil || bindings.ReadRequest == nil || bindings.CancelRequest == nil {
		return nil, errors.New("side request bindings are incomplete")
	}
	id := cfg.RuntimeID
	entry := &runtimeEntry{requests: bindings, ctx: ctx}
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

// Get borrows the published use cases without changing their lifecycle.
func Get(cfg *config.Config) (component.SideRequest, error) {
	entry, err := runtimes.lookup(cfg)
	if err != nil {
		return nil, err
	}
	return entry.requests, nil
}

// Context returns the existing owner's context for HTTP stream shutdown.
func Context(cfg *config.Config) (context.Context, error) {
	entry, err := runtimes.lookup(cfg)
	if err != nil {
		return nil, err
	}
	return entry.ctx, nil
}
