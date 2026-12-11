package cron

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

type Collector interface {
	Collect(context.Context, time.Time) error
}

// evidenceGC belongs to the application's resource owner. Repeated starts cannot create
// a second worker; Stop cancels and waits before shared storage is closed.
type evidenceGC struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

func (g *evidenceGC) Start(ctx context.Context, collector Collector) {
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
		runEvidenceGC(ctx, collector, timer.C)
	}()
}
func runEvidenceGC(ctx context.Context, collector Collector, ticks <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticks:
			if ctx.Err() != nil {
				return
			}
			if err := collector.Collect(ctx, now); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("collect evidence", "error", err)
			}
		}
	}
}
func (g *evidenceGC) Stop() {
	g.mu.Lock()
	g.closed = true
	cancel, done := g.cancel, g.done
	g.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// StartEvidenceGC owns the hourly cleanup worker and waits for its final operation.
func (g *Manager) StartEvidenceGC(ctx context.Context, collector Collector) bool {
	return g.Start(ctx, "evidence-gc", func(ctx context.Context) func() {
		var worker evidenceGC
		worker.Start(ctx, collector)
		return worker.Stop
	})
}
