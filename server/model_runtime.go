package server

import (
	"github.com/Autumn-27/artex/component/agentoptions"
	"github.com/Autumn-27/artex/component/agenttool"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Bind the application resources once. No agent is built during registration.
func (s *Server) bindModelExecution(cfg *config.Config, reader taskruntime.EngineReader) (func(), error) {
	options, err := agentoptions.New(cfg)
	if err != nil {
		return nil, err
	}
	registry, err := taskruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	execution := llmruntime.Execution{
		Runtime: s.modelRuntime(), Dir: s.dir, Proxy: s.agentProxy(),
		Options: options, Interceptor: s.interceptor, Tasks: registry,
	}
	if s.pg != nil {
		execution.Assembler = agenttool.New(cfg, hosttool.Resources{
			Context: s.ctx, Registry: registry, Engine: reader,
			Options: options, Evidence: s.evidence, Sync: s.skillSync,
			Runner: s.customToolRunner(),
		})
	}
	release, err := llmruntime.BindExecution(cfg, execution)
	if err != nil {
		return nil, err
	}
	s.agents.Execution = execution
	s.agents.Recorder = s.evidence
	return release, nil
}

func (r *Runtime) customToolRunner() hosttool.CustomRunner {
	return hosttool.CustomRunner{Dir: r.dir, Proxy: r.agentProxy()}
}
