// Package server coordinates application startup and background workers.
// The command owns the database pools, HTTP listener and shutdown signal.
package server

import (
	"context"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/server/cron"
	"github.com/Autumn-27/artex/server/startup"
)

// Prepare runs after PostgreSQL migration and before optional SQLite setup.
func Prepare(ctx context.Context) error {
	return startup.RecoverInterruptedRetests(ctx)
}

// StartMaintenance keeps update workers independent of request cancellation.
// The caller must defer the returned stop until HTTP draining has finished.
func StartMaintenance(boot dto.UpdateBootState) func() {
	return cron.StartMaintenance(context.Background(), boot)
}

// Lifetime coordinates one application run. Defer Shutdown before starting
// services so early returns follow the same cleanup path as normal exits.
type Lifetime struct {
	once      sync.Once
	jobs      cron.Manager
	resources startup.Resources
}

// Ready is the detached startup snapshot used to build the HTTP router.
type Ready struct {
	Config      config.Config
	WorkerCount int
}

// Start interleaves recovery and worker startup in dependency order. The
// listener outlives request cancellation and is joined by jobs.Stop.
func (l *Lifetime) Start(ctx context.Context, cfg *config.Config) (ready Ready, err error) {
	setup, err := l.resources.Initialize(ctx, cfg)
	if err != nil {
		return Ready{}, err
	}
	// Only the caller that claimed the resources may unwind this run.
	// Finish the startup reservation before Shutdown waits for users.
	defer func() {
		setup.Finish()
		if err != nil {
			l.Shutdown(err)
		}
	}()
	if proxy := setup.Listener(); proxy != nil {
		l.jobs.StartTrafficProxy(context.Background(), cfg.ProxyAddr, proxy)
	}
	work, err := setup.Bind(cfg, &l.jobs)
	if err != nil {
		return Ready{}, err
	}
	ctx = work.Context
	app := setup.RuntimeConfig()
	l.jobs.StartSideSnapshots(ctx, work.Flush)
	setup.ApplyRetryPolicy()
	l.jobs.StartSkillSync(ctx, work.Skills)
	setup.SeedBuiltins()
	l.jobs.StartEvidenceGC(ctx, work.Evidence)
	startup.SeedInterpreter()
	l.jobs.StartServices(ctx, &app, work.Reconcile)

	if err := setup.RestoreTasks(); err != nil {
		return Ready{}, err
	}
	l.jobs.StartInitialReconcile(ctx, work.Reconcile)
	l.jobs.StartTaskArchiveWorker(ctx, work.Dir, &app)
	setup.ConnectReviews()
	return Ready{Config: app, WorkerCount: setup.WorkerCount()}, nil
}

// Shutdown seals admission before joining workers. Their final writes and all
// other resource users must finish before startup bindings can be released.
func (l *Lifetime) Shutdown(cause error) {
	l.once.Do(func() {
		l.resources.Cancel(cause)
		l.jobs.Stop()
		l.resources.Close()
	})
}
