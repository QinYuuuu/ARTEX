package server

import legacy "github.com/Autumn-27/artex/internal/compat/tasks"

func (s *Server) tasksRuntime() legacy.Bindings {
	return legacy.Bindings{
		BeginOperationFunc:    s.engine.beginOperation,
		ControlTaskFunc:       s.controlTaskCore,
		ControlIntentFunc:     s.controlIntentCore,
		RerunIntentFunc:       s.rerunIntentCore,
		RerunBlockedFunc:      s.rerunBlockedCore,
		SendWorkerMessageFunc: s.sendWorkerMessageCore,
		ListGoalsFunc:         s.listGoalsBinding,
		AddGoalFunc:           s.addGoalBinding,
		EditGoalFunc:          s.editGoalBinding,
		DeleteGoalFunc:        s.deleteGoalBinding,
		ReplaceLLMFunc:        s.replaceLLMBinding,
		ResolveLLMFunc:        s.resolveLLMBinding,
	}
}
