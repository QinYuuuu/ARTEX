package server

import legacy "github.com/Autumn-27/artex/internal/compat/agents"

// The existing Server remains the sole owner of live Agent caches and locks.
// Remove this forwarding adapter when that runtime owner is migrated.
func (s *Server) agentsRuntime() legacy.Bindings {
	return legacy.Bindings{
		InvalidateProfilesFunc: s.invalidateProfileAgents,
		RefreshAgentsFunc: func() {
			s.invalidateTaskAgents()
			s.cfgMu.Lock()
			cfg, on := s.llmCfg, s.llmOn
			s.cfgMu.Unlock()
			if on {
				_ = s.applyLLM(cfg)
			}
		},
	}
}
