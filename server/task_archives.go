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

func (s *Server) startTaskArchiveWorker(cfg *config.Config) {
	_, signal, err := taskruntime.LookupArchives(cfg)
	if err != nil {
		log.Printf("[task-archive] initialize notifications: %v", err)
		return
	}
	worker, err := taskarchive.NewWorker(cfg, s.m.dir)
	if err != nil {
		log.Printf("[task-archive] initialize worker: %v", err)
		return
	}
	if !worker.Recover() {
		return
	}
	s.m.life.cron.StartTaskArchives(s.ctx, signal.Wake(), func() error { return worker.RunOne(s.ctx) })
	signal.NotifyWorker()
}

// RestoreTask rebuilds persisted handles and restores only the selected task's
// pause and deadline state under the application's lifetime.
func (e *Engine) RestoreTask(ctx context.Context, taskID int64) {
	id := strconv.FormatInt(taskID, 10)
	var restored *Task
	for _, task := range e.m.LoadExisting() {
		if task.ID == id {
			restored = task
			break
		}
	}
	if restored == nil {
		if task, ok := e.m.Task(id); ok {
			restored = task
		}
	}
	if restored == nil {
		return
	}
	lifecycle := restored.lifecycleSnapshot()
	if lifecycle.Paused {
		e.Pause(id, agent.AbortPausedOnReload)
	}
	if !db.IsTerminal(lifecycle.Status) {
		e.startDeadlineCoordinator(ctx, restored)
	}
}
