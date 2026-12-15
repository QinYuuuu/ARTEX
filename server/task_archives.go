package server

import (
	"log"

	"github.com/Autumn-27/artex/component/taskarchive"
	"github.com/Autumn-27/artex/config"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func (s *Server) startTaskArchiveWorker(cfg *config.Config) {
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
