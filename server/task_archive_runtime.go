package server

import (
	"context"
	"errors"

	"github.com/Autumn-27/artex/agent"
	legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"
)

func (s *Server) taskArchiveRuntime() legacy.Bindings {
	return legacy.Bindings{
		BeginArchiveFunc: s.beginTaskDelete,
		AbortArchiveFunc: s.abortTaskDelete,
		DrainArchiveFunc: s.drainArchive,
		ForgetTaskFunc: func(id string, numericID int64) {
			s.engine.StopTask(id)
			s.taskAgentMu.Lock()
			delete(s.taskAgents, id)
			s.taskAgentMu.Unlock()
			s.m.forgetTask(id, numericID)
		},
		LoadRestoredTaskFunc: s.loadRestoredTask,

		TaskSourcesFunc: func(id string) []int64 {
			if s.m == nil {
				return nil
			}
			if task, ok := s.m.Task(id); ok {
				return task.lifecycleSnapshot().SourceTaskIDs
			}
			return nil
		},
		NotifyWorkerFunc: s.notifyTaskArchiveWorker,
	}
}

func (s *Server) drainArchive(ctx context.Context, id string) error {
	s.cancelTaskChat(id, agent.AbortTaskDeleted)
	drainCtx, cancel := context.WithTimeout(ctx, taskDeleteDrainTimeout)
	defer cancel()
	if err := s.waitTaskQuiescent(drainCtx, id); err != nil {
		return errors.New("任务仍有运行中的 Agent，请先暂停后重试归档")
	}
	return s.drainTaskSideQuestions(drainCtx, id)
}
