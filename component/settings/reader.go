package settings

import "github.com/Autumn-27/artex/common/dto"

func (s *service) Workers() int {
	if s.store == nil {
		return defaultWorkers
	}
	v, ok, err := s.store.GetSetting(settingWorkers)
	if err != nil || !ok {
		return defaultWorkers
	}
	return parseWorkers(v)
}

func (s *service) ConcurrencyLimit() (enabled bool, limit int) {
	if s.store == nil {
		return false, 0
	}
	on, _, _ := s.store.GetSetting(settingConcurrencyOn)
	if !parseConcurrencyEnabled(on) {
		return false, 0
	}
	limit = defaultConcurrencyLimit
	if v, ok, _ := s.store.GetSetting(settingConcurrencyLimit); ok {
		limit = parseConcurrencyLimit(v)
	}
	return true, limit
}

func (s *service) NoaCompactionEnabled() bool {
	return s.store != nil && s.store.GetBool(settingNoaCompaction, false)
}

// WebSearchOptions uses a detached shared-state snapshot. Only DeepSeek's
// credentials are resolved afresh from the active profile, as before.
func (s *service) WebSearchOptions(state dto.WebSearchState) dto.WebSearchOptions {
	backend := parseWebSearchBackend(state.WebSearchBackend)
	out := dto.WebSearchOptions{
		Enabled:  webSearchEnabled(state.WebSearchEnabled, backend, state.BraveKey, state.TavilyKey),
		Backend:  backend,
		BraveKey: state.BraveKey, TavilyKey: state.TavilyKey, Proxy: state.WebSearchProxy,
	}
	if state.WebSearchBackend == "deepseek" && s.store != nil {
		if profile, err := s.store.ActiveProfile(); err == nil && profile != nil {
			out.DeepSeekBaseURL, out.DeepSeekAPIKey, out.DeepSeekModel = profile.BaseURL, profile.APIKey, profile.Model
		}
	}
	return out
}
