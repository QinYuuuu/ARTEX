package server

import (
	"github.com/Autumn-27/artex/common/dto"
	legacy "github.com/Autumn-27/artex/internal/compat/settings"
)

func (s *Server) settingsRuntime() legacy.Bindings {
	return legacy.Bindings{
		SnapshotFunc: func() dto.SettingsState {
			m := s.m
			m.mu.RLock()
			defer m.mu.RUnlock()
			return dto.SettingsState{
				TrafficCapture: m.trafficOn, LLMRecord: m.llmRecOn,
				WebSearchEnabled: m.webSearchOn, WebSearchBackend: m.webSearchBackend,
				BraveKey: m.braveKey, TavilyKey: m.tavilyKey,
				WebSearchProxy: m.webSearchProxy, GlobalProxy: m.globalProxy,
			}
		},
		PublishTrafficFunc: func(on bool) {
			s.m.mu.Lock()
			s.m.trafficOn = on
			s.m.mu.Unlock()
			s.m.syncBrowserMCPProxy()
		},
		PublishRecordingFunc: func(on bool) {
			s.m.mu.Lock()
			s.m.llmRecOn = on
			s.m.mu.Unlock()
		},
		PublishGlobalProxyFunc: func(proxy string) error {
			s.m.mu.Lock()
			s.m.globalProxy = proxy
			s.m.mu.Unlock()
			if s.m.traffic != nil {
				if err := s.m.traffic.SetUpstreamProxy(proxy); err != nil {
					return err
				}
			}
			s.m.syncBrowserMCPProxy()
			return nil
		},
		PublishSearchFunc: func(in dto.WebSearchUpdate) {
			s.m.mu.Lock()
			defer s.m.mu.Unlock()
			if in.Enabled != nil {
				s.m.webSearchOn = *in.Enabled
			}
			if in.Backend != nil {
				s.m.webSearchBackend = *in.Backend
			}
			if in.BraveKey != nil {
				s.m.braveKey = *in.BraveKey
			}
			if in.TavilyKey != nil {
				s.m.tavilyKey = *in.TavilyKey
			}
			if in.Proxy != nil {
				s.m.webSearchProxy = *in.Proxy
			}
		},
		InvalidateProfilesFunc: s.invalidateProfileAgents,
		RebuildFunc: func() error {
			s.cfgMu.Lock()
			cfg, on := s.llmCfg, s.llmOn
			s.cfgMu.Unlock()
			if on {
				return s.applyLLM(cfg)
			}
			return nil
		},
		ReconcileConcurrencyFunc: func() { s.m.cron.Reconcile(s.ctx, s.reconcileConcurrency) },
	}
}
