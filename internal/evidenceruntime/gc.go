// Package evidenceruntime owns evidence collection workers and their lifetime.
package evidenceruntime

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

type Collector interface {
	Collect(context.Context, time.Time) error
}

// GC belongs to the application's resource owner. Repeated starts cannot create
// a second worker; Stop cancels and waits before shared storage is closed.
type GC struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

func (g *GC) Start(ctx context.Context, collector Collector) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.done != nil {
		return
	}
	ctx, g.cancel = context.WithCancel(ctx)
	g.done = make(chan struct{})
	go func() {
		defer close(g.done)
		timer := time.NewTicker(time.Hour)
		defer timer.Stop()
		run(ctx, collector, timer.C)
	}()
}
func run(ctx context.Context, collector Collector, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticks:
			if ctx.Err() != nil {
				return
			}
			if err := collector.Collect(ctx, now); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("[evidence] cleanup failed: %v", err)
			}
		}
	}
}
func (g *GC) Stop() {
	g.mu.Lock()
	g.closed = true
	cancel, done := g.cancel, g.done
	g.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}
