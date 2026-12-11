package server

import legacy "github.com/Autumn-27/artex/internal/compat/taskarchive"

func (s *Server) taskArchiveRuntime() legacy.Bindings {
	return legacy.Bindings{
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
