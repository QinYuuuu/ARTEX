package cron

import (
	"context"
	"time"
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
