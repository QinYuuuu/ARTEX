package server

import (
	"context"
	"log"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component/taskarchive"
	"github.com/Autumn-27/artex/config"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (s *TaskCoordinator) startTaskArchiveWorker(cfg *config.Config) {
	_, signal, err := taskruntime.LookupArchives(cfg)
	if err != nil {
		log.Printf("[task-archive] initialize notifications: %v", err)
		return
	}
	worker, err := taskarchive.NewWorker(cfg, s.dir)
	if err != nil {
		log.Printf("[task-archive] initialize worker: %v", err)
		return
	}
	if !worker.Recover() {
		return
	}
	s.life.cron.StartTaskArchives(s.ctx, signal.Wake(), func() error { return worker.RunOne(s.ctx) })
	signal.NotifyWorker()
}

// RestoreTask rebuilds persisted handles and restores only the selected task's
// pause and deadline state under the application's lifetime.
func (c taskEngineControl) RestoreTask(ctx context.Context, taskID int64) {
	id := strconv.FormatInt(taskID, 10)
	registry := c.s.taskRegistry()
	var restored taskruntime.Handle
	for _, task := range c.s.taskStorage().loadExisting(registry) {
		if task.TaskID() == id {
			restored = task
			break
		}
	}
	if restored == nil {
		restored, _ = registry.LookupExact(id)
	}
	if restored == nil {
		return
	}
	lifecycle := restored.LifecycleState()
	if lifecycle.Paused {
		c.s.engine.Pause(id, agent.AbortPausedOnReload)
	}
	if !lifecycle.Terminal {
		c.s.engine.startDeadlineCoordinator(ctx, restored)
	}
}
