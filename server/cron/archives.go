package cron

import (
	"context"
	"log/slog"
	"time"
)

// StartTaskArchives must follow successful startup recovery. The task owner
// supplies one atomic job operation and the existing coalesced wake channel.
func (g *Manager) StartTaskArchives(ctx context.Context, wake <-chan struct{}, runOne func() error) bool {
	return g.Go(ctx, "task-archive", func(ctx context.Context) {
		Poll(ctx, 2*time.Second, wake, func() {
			if err := runOne(); err != nil {
				slog.Warn("process archive job", "error", err)
			}
		})
	})
}
