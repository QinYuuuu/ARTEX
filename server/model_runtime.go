package server

import (
	"github.com/Autumn-27/artex/component/agentoptions"
	"github.com/Autumn-27/artex/config"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
)

func (m *Manager) modelRuntime() *llmruntime.Runtime {
	m.modelsOnce.Do(func() {
		if m.models == nil {
			m.models = &llmruntime.Runtime{}
		}
		m.models.Initialize()
	})
	return m.models
}

// Bind the application resources once. No agent is built during registration.
func (s *Server) bindModelExecution(cfg *config.Config) (func(), error) {
	options, err := agentoptions.New(cfg)
	if err != nil {
		return nil, err
	}
	m := s.m
	models, registry := m.modelRuntime(), m.taskRegistry()
	execution := llmruntime.Execution{
		Runtime: models, Dir: m.dir, Proxy: m.agentProxy(),
		Options: options, Interceptor: m.interceptor, Tasks: registry,
	}
	release, err := llmruntime.BindExecution(cfg, execution)
	if err != nil {
		return nil, err
	}
	s.agents = llmruntime.TaskExecution{
		Execution: execution, Control: s.engine, Recorder: s.evidence,
	}
	return release, nil
}
