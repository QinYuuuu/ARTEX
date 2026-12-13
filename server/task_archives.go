package server

import (
	"context"
	"log"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component/taskarchive"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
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
func (e *Engine) RestoreTask(ctx context.Context, taskID int64) {
	id := strconv.FormatInt(taskID, 10)
	var restored *Task
	if e.tasks != nil && e.registry != nil {
		for _, task := range e.tasks.loadExisting(e.registry) {
			if task.ID == id {
				restored = task
				break
			}
		}
	}
	if restored == nil && e.registry != nil {
		if task, ok := lookupTask(e.registry, id); ok {
			restored = task
		}
	}
	if restored == nil {
		return
	}
	lifecycle := restored.state.SnapshotLifecycle()
	if lifecycle.Paused {
		e.Pause(id, agent.AbortPausedOnReload)
	}
	if !db.IsTerminal(lifecycle.Status) {
		e.startDeadlineCoordinator(ctx, restored)
	}
}
