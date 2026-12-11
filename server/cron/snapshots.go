package cron

import (
	"context"
	"time"
)

// StartSideSnapshots returns a completion signal covering the final flush.
// State, snapshot merging, and storage remain owned by the runtime operation.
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
