package server

import (
	"context"

	legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"
)

func (s *Server) taskArchiveRuntime() legacy.Bindings {
	return legacy.Bindings{
		BeginArchiveFunc: s.beginTaskDelete,
		AbortArchiveFunc: s.abortTaskDelete,
		DrainArchiveFunc: s.drainArchive,
		ForgetTaskFunc: func(id string, numericID int64) {
			s.engine.StopTask(id)
			s.evictTaskAgents(id)
			s.m.taskRegistry().Forget(id, numericID)
		},
		LoadRestoredTaskFunc: s.loadRestoredTask,
		NotifyWorkerFunc:     s.notifyTaskArchiveWorker,
	}
}

func (s *Server) drainArchive(ctx context.Context, id string) error {
	return s.taskDrain().Wait(ctx, id, "任务仍有运行中的 Agent，请先暂停后重试归档")
}
