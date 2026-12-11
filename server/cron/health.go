package cron

import (
	"context"
	"log/slog"

	"github.com/Autumn-27/artex/db"
)

func (g *Manager) PersistLLMHealth(ctx context.Context, pg *db.DB, health db.LLMHealth) bool {
	return g.Submit(ctx, func(context.Context) {
		if err := pg.SaveLLMHealth(health); err != nil {
			slog.Warn("persist model health", "error", err)
		}
	})
}

func (g *Manager) ClearLLMHealth(ctx context.Context, pg *db.DB, id int64) bool {
	return g.Submit(ctx, func(context.Context) { _ = pg.ClearLLMHealth(id) })
}
