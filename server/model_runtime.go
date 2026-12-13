package server

import (
	"github.com/Autumn-27/artex/component/agentoptions"
	"github.com/Autumn-27/artex/config"
	evidence "github.com/Autumn-27/artex/internal/compat/findingevidence"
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
		Execution: execution, Control: s.engine, Recorder: evidence.New(cfg, m.dir),
	}
	return release, nil
}

// chatUnavailableReason explains why no ChatAgent could be resolved, so the user
// knows whether to add a config, activate one, or pick one for this conversation
// — rather than a flat "not configured" that hides which of those it is.
func (s *Server) chatUnavailableReason() string {
	if s.m.pg != nil {
		if profiles, err := s.m.pg.ListProfiles(); err == nil && len(profiles) == 0 {
			return "尚未配置 LLM：请到 系统 → LLM 配置 添加一个配置"
		}
		if active, err := s.m.pg.ActiveProfile(); err == nil && active == nil {
			return "没有已激活的 LLM 配置：请到 系统 → LLM 配置 激活一个，或在本对话为该会话指定一个配置"
		}
	}
	return "LLM 未就绪，无法对话：请检查 系统 → LLM 配置是否有可用且已激活的配置"
}
