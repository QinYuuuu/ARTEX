package settings

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
)

// Reader shares the settings read path between the settings service and
// components that need configuration before model execution is available.
type Reader struct {
	store    db.SettingsStore
	profiles db.LLMStore
	state    settingsState
}

// NewReader borrows the existing settings state without binding a model.
func NewReader(cfg *config.Config) (*Reader, error) {
	state, err := settingsruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &Reader{store: db.NewSettingsStore(), profiles: db.NewLLMStore(), state: state}, nil
}

func (s *Reader) CurrentWebSearch() dto.WebSearchOptions {
	if s.state == nil {
		return s.WebSearchOptions(dto.WebSearchState{})
	}
	return s.WebSearchOptions(s.state.Snapshot())
}

func (s *Reader) InjectPlannerConstraints() bool {
	return s.store == nil || s.store.GetBool(settingConstraintsInjectPlanner, true)
}

func (s *Reader) InjectWorkerConstraints() bool {
	return s.store == nil || s.store.GetBool(settingConstraintsInjectWorker, true)
}

func (s *Reader) FindingTrafficBindingEnabled() bool {
	return s.store != nil && s.store.GetBool(settingAgentTrafficBinding, false)
}

func (s *Reader) Workers() int {
	if s.store == nil {
		return defaultWorkers
	}
	v, ok, err := s.store.GetSetting(settingWorkers)
	if err != nil || !ok {
		return defaultWorkers
	}
	return parseWorkers(v)
}

func (s *Reader) ConcurrencyLimit() (enabled bool, limit int) {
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

func (s *Reader) NoaCompactionEnabled() bool {
	return s.store != nil && s.store.GetBool(settingNoaCompaction, false)
}

// WebSearchOptions uses a detached shared-state snapshot. Only DeepSeek's
// credentials are resolved afresh from the active profile, as before.
func (s *Reader) WebSearchOptions(state dto.WebSearchState) dto.WebSearchOptions {
	backend := parseWebSearchBackend(state.WebSearchBackend)
	out := dto.WebSearchOptions{
		Enabled:  webSearchEnabled(state.WebSearchEnabled, backend, state.BraveKey, state.TavilyKey),
		Backend:  backend,
		BraveKey: state.BraveKey, TavilyKey: state.TavilyKey, Proxy: state.WebSearchProxy,
	}
	if state.WebSearchBackend == "deepseek" && s.profiles != nil {
		if profile, err := s.profiles.ActiveProfile(); err == nil && profile != nil {
			out.DeepSeekBaseURL, out.DeepSeekAPIKey, out.DeepSeekModel = profile.BaseURL, profile.APIKey, profile.Model
		}
	}
	return out
}
