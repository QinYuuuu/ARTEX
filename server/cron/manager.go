// Package cron owns application worker lifetimes, independently of HTTP
// handlers. Business operations remain in their respective components.
package cron

import (
	"context"
	"sync"
	"time"
)

// Manager starts each named worker at most once. Its zero value is ready to use.
// Stop prevents new starts, cancels all workers, and waits for their cleanup.
type Manager struct {
	mu      sync.Mutex
	workers map[string]context.CancelFunc
	pending map[*submission]context.CancelFunc
	closed  bool
	wg      sync.WaitGroup
}

// A nonzero size gives each pending submission a distinct pointer key.
type submission byte

// Submit tracks one invocation of recurring on-demand background work. Unlike
// named startup workers, every accepted invocation runs and releases its entry
// on completion. Stop rejects new submissions and joins accepted work.
func (g *Manager) Submit(parent context.Context, run func(context.Context)) bool {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithCancel(parent)
	job := new(submission)
	if g.pending == nil {
		g.pending = make(map[*submission]context.CancelFunc)
	}
	g.pending[job] = cancel
	g.wg.Add(1)
	g.mu.Unlock()
	go func() {
		defer g.wg.Done()
		defer cancel()
		defer func() { g.mu.Lock(); delete(g.pending, job); g.mu.Unlock() }()
		run(ctx)
	}()
	return true
}

func (g *Manager) Go(parent context.Context, name string, run func(context.Context)) bool {
	return g.Start(parent, name, func(ctx context.Context) func() {
		done := make(chan struct{})
		go func() { defer close(done); run(ctx) }()
		return func() { <-done }
	})
}

// Start adopts a resource with its own worker. start runs synchronously and
// returns a function that waits for cleanup after cancellation. It must not
// call back into this Manager. This preserves synchronous resource preparation.
func (g *Manager) Start(parent context.Context, name string, start func(context.Context) func()) bool {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return false
	}
	if _, ok := g.workers[name]; ok {
		g.mu.Unlock()
		return false
	}
	if g.workers == nil {
		g.workers = make(map[string]context.CancelFunc)
	}
	ctx, cancel := context.WithCancel(parent)
	g.workers[name] = cancel
	g.wg.Add(1)
	g.mu.Unlock()
	// Preparation may perform I/O. Stop must be able to cancel its context
	// while still waiting for preparation and cleanup to complete.
	stop := start(ctx)
	go func() {
		defer g.wg.Done()
		<-ctx.Done()
		if stop != nil {
			stop()
		}
	}()
	return true
}

func (g *Manager) Stop() {
	g.mu.Lock()
	g.closed = true
	for _, cancel := range g.workers {
		cancel()
	}
	for _, cancel := range g.pending {
		cancel()
	}
	g.mu.Unlock()
	g.wg.Wait()
}

// Every runs serially on each tick until cancellation. The first run waits for
// the first tick; callers retain ownership of final flushing, if needed.
func Every(ctx context.Context, interval time.Duration, step func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			step(ctx)
		}
	}
}

// Poll runs once immediately, then on a coalesced wake signal or periodic tick.
func Poll(ctx context.Context, interval time.Duration, wake <-chan struct{}, step func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		step()
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}
