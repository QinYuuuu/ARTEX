package cron

import (
	"context"
	"log/slog"
	"time"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/runtime/taskarchive"
)

// StartTaskArchiveWorker reserves the worker name before recovery so a repeated
// start cannot reset a job that the running worker has already claimed.
func (g *Manager) StartTaskArchiveWorker(ctx context.Context, dir string, cfg *config.Config) {
	g.Start(ctx, "task-archive", func(ctx context.Context) func() {
		worker, err := taskarchive.NewWorker(cfg, dir)
		if err != nil {
			slog.Warn("initialize task archive worker", "error", err)
			return nil
		}
		return startTaskArchives(ctx, worker)
	})
}

// Recovery is synchronous. The serial poller finishes the current job before
// the manager releases its reservation and shared storage can be closed.
func startTaskArchives(ctx context.Context, worker taskarchive.Worker) func() {
	if !worker.Recover() {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Poll(ctx, 2*time.Second, worker.Wake(), func() {
			if err := worker.RunOne(ctx); err != nil {
				slog.Warn("process archive job", "error", err)
			}
		})
	}()
	return func() { <-done }
}
