package server

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/llmruntime"
	"github.com/Autumn-27/norma/llm"
)

// Agent construction still lives in server during migration. Model resources
// and the locks protecting them have a single owner in llmruntime.
type modelRuntime interface {
	ActiveConfig() (dto.ModelConfig, string, bool)
	LoadProfileConfig(int64) (dto.ModelConfig, bool)
	ProviderForProfile(int64) (llm.Provider, dto.ModelConfig, bool)
	NewProvider(dto.ModelConfig, string) (llm.Provider, error)
	PoolForActive(int64, llm.Provider, dto.ModelConfig) llm.Provider
	PoolForBinding(int64, llm.Provider, dto.ModelConfig) llm.Provider
	Invalidate()
	ApplyRetryPolicy()
	HealthSnapshot() map[int64]dto.LLMHealthState
	ResetHealth(int64)
}

func (s *Server) modelRuntime() modelRuntime {
	if s.models != nil {
		return s.models
	}
	return s.m.modelRuntime()
}

func (m *Manager) modelRuntime() *llmruntime.Runtime {
	m.modelsOnce.Do(func() {
		if m.models == nil {
			m.models = &llmruntime.Runtime{}
		}
		m.models.Initialize()
	})
	return m.models
}
