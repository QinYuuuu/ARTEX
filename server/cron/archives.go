package cron

import (
	"context"
	"log"
	"log/slog"
	"time"

	"github.com/Autumn-27/artex/component/taskarchive"
	"github.com/Autumn-27/artex/config"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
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

func (g *Manager) StartTaskArchiveWorker(ctx context.Context, dir string, cfg *config.Config) {
	_, signal, err := taskruntime.LookupArchives(cfg)
	if err != nil {
		log.Printf("[task-archive] initialize notifications: %v", err)
		return
	}
	worker, err := taskarchive.NewWorker(cfg, dir)
	if err != nil {
		log.Printf("[task-archive] initialize worker: %v", err)
		return
	}
	if !worker.Recover() {
		return
	}
	g.StartTaskArchives(ctx, signal.Wake(), func() error { return worker.RunOne(ctx) })
	signal.NotifyWorker()
}
