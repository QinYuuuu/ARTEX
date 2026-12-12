package server

import (
	"github.com/Autumn-27/artex/common/dto"
	legacy "github.com/Autumn-27/artex/internal/compat/llm"
	"github.com/Autumn-27/artex/internal/llmruntime"
)

func (s *Server) llmRuntime() legacy.Bindings {
	return legacy.Bindings{
		CurrentFunc: func() (dto.LLMConfig, bool) {
			s.cfgMu.Lock()
			defer s.cfgMu.Unlock()
			c := s.llmCfg
			return dto.LLMConfig{Provider: c.Provider(), Model: c.Model, BaseURL: c.BaseURL, APIKey: c.APIKey, Proxy: c.Proxy,
				RatePerSecond: c.RatePerSecond, RatePerMinute: c.RatePerMinute, ContextWindowK: c.ContextWindowK,
				ThinkingType: c.ThinkingType, ReasoningEffort: c.ReasoningEffort, Streaming: c.Stream, SessionHeaderKey: c.SessionHeaderKey}, s.llmOn
		},
		CurrentProfileNameFunc: func() string {
			s.cfgMu.Lock()
			defer s.cfgMu.Unlock()
			return s.llmProf
		},
		InvalidateProfilesFunc: s.invalidateProfileAgents,
		ReapplyActiveFunc:      s.reapplyActiveProfile,
		ApplyRetryPolicyFunc:   s.applyRetryPolicy,
		LoadActiveFunc:         func() bool { _, ok := s.loadLLMConfig(); return ok },
		ApplyConfigFunc:        func(in dto.LLMConfig) error { return s.applyLLM(llmruntime.ConfigFrom(in)) },
		HealthSnapshotFunc:     func() map[int64]dto.LLMHealthState { return s.modelRuntime().HealthSnapshot() },
		ResetHealthFunc:        func(id int64) { s.modelRuntime().ResetHealth(id) },
		PoolSettingsFunc: func() (bool, bool) {
			if s.m == nil {
				return false, false
			}
			return s.m.LLMPoolEnabled(), s.m.LLMPoolBindFallback()
		},
		RestoreTasksAfterDeleteFunc: func() { s.restoreTasksAfterProfileDelete(s.m.pg) },
	}
}
