package server

import (
	"github.com/Autumn-27/artex/component/agentoptions"
	"github.com/Autumn-27/artex/component/agenttool"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
)

// Bind the application resources once. No agent is built during registration.
func (s *Server) bindModelExecution(cfg *config.Config) (func(), error) {
	options, err := agentoptions.New(cfg)
	if err != nil {
		return nil, err
	}
	models, registry := s.modelRuntime(), s.taskRegistry()
	execution := llmruntime.Execution{
		Runtime: models, Dir: s.dir, Proxy: s.agentProxy(),
		Options: options, Interceptor: s.interceptor, Tasks: registry,
	}
	if s.pg != nil {
		execution.Assembler = agenttool.New(cfg, hosttool.Resources{
			Context: s.ctx, Registry: registry, Engine: s.reader,
			Actions: taskToolActions{tasks: s.TaskCoordinator, cfg: cfg},
			Options: options, Evidence: s.evidence, Sync: s.skillSync,
			Runner: s.customToolRunner(),
		})
	}
	release, err := llmruntime.BindExecution(cfg, execution)
	if err != nil {
		return nil, err
	}
	s.agents = llmruntime.TaskExecution{
		Execution: execution, Control: s.agentControl(), Recorder: s.evidence,
	}
	return release, nil
}

func (r *Runtime) customToolRunner() hosttool.CustomRunner {
	return hosttool.CustomRunner{Dir: r.dir, Proxy: r.agentProxy()}
}
