package server

import (
	"log"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component/taskarchive"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (s *Server) startTaskArchiveWorker() {
	if s.m == nil || s.m.taskArchives == nil {
		return
	}
	cfg, err := s.bindRuntime()
	if err != nil {
		log.Printf("[task-archive] initialize config: %v", err)
		return
	}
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

func (s *Server) loadRestoredTask(taskID int64) {
	id := strconv.FormatInt(taskID, 10)
	var restored *Task
	for _, task := range s.m.LoadExisting() {
		if task.ID == id {
			restored = task
			break
		}
	}
	if restored == nil {
		if task, ok := s.m.Task(id); ok {
			restored = task
		}
	}
	if restored == nil {
		return
	}
	lifecycle := restored.lifecycleSnapshot()
	if lifecycle.Paused {
		s.engine.Pause(id, agent.AbortPausedOnReload)
	}
	if !isTerminalStatus(lifecycle.Status) {
		s.engine.startDeadlineCoordinator(s.ctx, restored)
	}
}
