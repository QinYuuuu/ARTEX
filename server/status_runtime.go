package server

import statuscompat "github.com/Autumn-27/artex/internal/compat/status"

func (s *Server) statusRuntime() statuscompat.Bindings {
	return statuscompat.Bindings{
		ReadyFunc: s.engine.Ready,
		ResolveTaskFunc: func(id string) (statuscompat.Task, bool) {
			task := s.m.ResolveTask(id)
			if task == nil {
				return nil, false
			}
			return statusTask{task: task, engine: s.engine}, true
		},
	}
}

type statusTask struct {
	task   *Task
	engine *Engine
}

func (t statusTask) Info() statuscompat.TaskInfo {
	return statuscompat.TaskInfo{ID: t.task.ID, Description: t.task.Description,
		Goal: t.task.Goal, ExplorationID: t.task.Store.ID()}
}

func (t statusTask) Ready() bool { return t.engine.ReadyFor(t.task) }

func (t statusTask) State() statuscompat.EngineState {
	return statuscompat.EngineState{
		LastActivity: t.engine.LastActivity(t.task.ID),
		Paused:       t.engine.IsPaused(t.task.ID), ActiveCalls: t.engine.ActiveLLMCalls(t.task.ID),
		Ready: t.engine.ReadyFor(t.task), Started: t.engine.Started(t.task.ID),
	}
}
