package server

import (
	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/common/dto"
	legacy "github.com/Autumn-27/artex/internal/compat/llm"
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
		InvalidateProfilesFunc: s.invalidateProfileAgents,
		ReapplyActiveFunc:      s.reapplyActiveProfile,
		ApplyRetryPolicyFunc:   s.applyRetryPolicy,
		LoadActiveFunc:         func() bool { _, ok := s.loadLLMConfig(); return ok },
		ApplyConfigFunc: func(in dto.LLMConfig) error {
			c := llmclient.ConfigFrom(in.Provider, in.Model, in.BaseURL, in.APIKey, in.Proxy)
			c.RatePerSecond, c.RatePerMinute = in.RatePerSecond, in.RatePerMinute
			c.ContextWindowK = in.ContextWindowK
			c.ThinkingType, c.ReasoningEffort = in.ThinkingType, in.ReasoningEffort
			c.Stream, c.SessionHeaderKey = in.Streaming, in.SessionHeaderKey
			return s.applyLLM(c)
		},
		HealthSnapshotFunc: func() map[int64]dto.LLMHealthState {
			out := make(map[int64]dto.LLMHealthState)
			for id, st := range s.llmHealth.Snapshot() {
				out[id] = dto.LLMHealthState{Fails: st.Fails, Trips: st.Trips, OpenUntil: st.OpenUntil, LastError: st.LastError, LastAt: st.LastAt}
			}
			return out
		},
		ResetHealthFunc: func(id int64) { s.llmHealth.Reset(id) },
		PoolSettingsFunc: func() (bool, bool) {
			if s.m == nil {
				return false, false
			}
			return s.m.LLMPoolEnabled(), s.m.LLMPoolBindFallback()
		},
		RestoreTasksAfterDeleteFunc: func() { s.restoreTasksAfterProfileDelete(s.m.pg) },
	}
}
