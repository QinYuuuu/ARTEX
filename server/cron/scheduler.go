package cron

import (
	"context"
	"log"
	"time"

	triggercomponent "github.com/Autumn-27/artex/component/trigger"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

// StartScheduler owns the existing five-second schedule. Preparation and each
// business pass are supplied by the task owner during migration.
func (g *Manager) StartScheduler(ctx context.Context, prepare func(), step func()) bool {
	return g.Go(ctx, "scheduler", func(ctx context.Context) {
		prepare()
		Every(ctx, 5*time.Second, func(context.Context) { step() })
	})
}

func (g *Manager) StartInitialReconcile(ctx context.Context, reconcile func()) bool {
	return g.Go(ctx, "initial-reconcile", func(context.Context) { reconcile() })
}

func (g *Manager) Reconcile(ctx context.Context, reconcile func()) bool {
	return g.Submit(ctx, func(context.Context) { reconcile() })
}

// StartServices starts independent workers after seeding. A trigger failure
// must not prevent notification delivery, discovery or log persistence.
func (g *Manager) StartServices(ctx context.Context, cfg *config.Config, reconcile func()) {
	if triggers, err := triggercomponent.New(cfg); err != nil {
		log.Printf("[trigger] initialize: %v", err)
	} else {
		g.StartScheduler(ctx, triggers.Init, func() {
			reconcile()
			triggers.Tick()
		})
	}
	g.StartNotifier(ctx, cfg)
	g.StartMCPDiscovery(ctx, cfg)
	g.StartLogPersistence(ctx, db.NewLogStore())
}
