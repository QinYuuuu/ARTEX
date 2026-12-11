package cron

import (
	"context"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/logruntime"
)

// Logruntime owns the ring and queue. Cron adopts its worker, preserving the
// synchronous history restore and joining persistence before storage closes.
func (g *Manager) StartLogPersistence(ctx context.Context, pg *db.DB) bool {
	return g.Start(ctx, "log-persistence", func(ctx context.Context) func() {
		return logruntime.StartPersistence(ctx, pg)
	})
}
