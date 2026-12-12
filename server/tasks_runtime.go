package server

import legacy "github.com/Autumn-27/artex/internal/compat/tasks"

func (s *Server) tasksRuntime() legacy.Bindings {
	return legacy.Bindings{
		ControlTaskFunc:       s.controlTaskCore,
		ControlIntentFunc:     s.controlIntentCore,
		SendWorkerMessageFunc: s.sendWorkerMessageCore,
		ReplaceLLMFunc:        s.replaceLLMBinding,
		ResolveLLMFunc:        s.resolveLLMBinding,
	}
}
