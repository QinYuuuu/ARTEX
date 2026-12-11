package server

import (
	"log"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/taskarchive"
)

func (s *Server) archiveWorker() (component.TaskArchiveWorker, error) {
	cfg, err := s.httpConfig()
	if err != nil {
		return nil, err
	}
	return taskarchive.NewWorker(cfg, s.m.dir)
}
func (s *Server) startTaskArchiveWorker() {
	if s.m == nil || s.m.taskArchives == nil {
		return
	}
	worker, err := s.archiveWorker()
	if err != nil {
		log.Printf("[task-archive] initialize worker: %v", err)
		return
	}
	if !worker.Recover() {
		return
	}
	s.m.cron.StartTaskArchives(s.ctx, s.archiveWake, func() error { return worker.RunOne(s.ctx) })
	s.notifyTaskArchiveWorker()
}
func (s *Server) notifyTaskArchiveWorker() {
	if s == nil || s.archiveWake == nil {
		return
	}
	select {
	case s.archiveWake <- struct{}{}:
	default:
	}
}
func (s *Server) runOneTaskArchiveJob() error {
	worker, err := s.archiveWorker()
	if err != nil {
		return err
	}
	return worker.RunOne(s.ctx)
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
