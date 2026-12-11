package cron

import (
	"context"
	notifycomponent "github.com/Autumn-27/artex/component/notify"
	"github.com/Autumn-27/artex/config"
	"log/slog"
	"time"
)

// StartNotifier keeps notification delivery serial and independent of task scheduling.
func (g *Manager) StartNotifier(ctx context.Context, cfg *config.Config) bool {
	return g.Go(ctx, "notifier", func(ctx context.Context) {
		delivery, err := notifycomponent.NewDelivery(cfg)
		if err != nil {
			slog.Warn("initialize notification delivery", "error", err)
			return
		}
		Every(ctx, 3*time.Second, delivery.DeliverPending)
	})
}
