package server

import (
	"github.com/Autumn-27/artex/component/agentoptions"
	"github.com/Autumn-27/artex/config"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
)

// Bind the application resources once. No agent is built during registration.
func (s *Runtime) bindModelExecution(cfg *config.Config) (func(), error) {
	options, err := agentoptions.New(cfg)
	if err != nil {
		return nil, err
	}
	models, registry := s.modelRuntime(), s.taskRegistry()
	execution := llmruntime.Execution{
		Runtime: models, Dir: s.dir, Proxy: s.agentProxy(),
		Options: options, Interceptor: s.interceptor, Tasks: registry,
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
