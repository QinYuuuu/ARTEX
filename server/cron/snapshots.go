package cron

import (
	"context"
	"time"
)

// StartSideSnapshots returns a completion signal covering the final flush.
// The component flushes snapshots; the runtime owns their state and locks.
func (g *Manager) StartSideSnapshots(ctx context.Context, flush func()) <-chan struct{} {
	done := make(chan struct{})
	if !g.Go(ctx, "side-snapshots", func(ctx context.Context) {
		defer close(done)
		defer flush()
		Every(ctx, 250*time.Millisecond, func(context.Context) { flush() })
	}) {
		close(done)
	}
	return done
}
