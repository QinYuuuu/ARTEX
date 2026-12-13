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
				TrafficCapture: m.trafficOn, GlobalProxy: m.globalProxy,
			}
		},
		PublishTrafficFunc: func(on bool) {
			s.m.mu.Lock()
			s.m.trafficOn = on
			s.m.mu.Unlock()
			s.m.syncBrowserMCPProxy()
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
