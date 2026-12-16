package settings

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
)

// Reader provides configuration reads for the settings service.
type Reader struct {
	store    db.SettingsStore
	profiles db.LLMStore
	state    settingsruntime.State
}

// NewReader borrows the existing settings state without binding a model.
func NewReader(cfg *config.Config) (*Reader, error) {
	state, err := settingsruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &Reader{store: db.NewSettingsStore(), profiles: db.NewLLMStore(), state: state}, nil
}

func (s *Reader) InjectPlannerConstraints() bool {
	return settingsruntime.InjectPlannerConstraints(s.store)
}

func (s *Reader) InjectWorkerConstraints() bool {
	return settingsruntime.InjectWorkerConstraints(s.store)
}

func (s *Reader) FindingTrafficBindingEnabled() bool {
	return settingsruntime.FindingTrafficBindingEnabled(s.store)
}

func (s *Reader) Workers() int { return settingsruntime.Workers(s.store) }

func (s *Reader) ConcurrencyLimit() (bool, int) {
	return settingsruntime.ConcurrencyLimit(s.store)
}

func (s *Reader) NoaCompactionEnabled() bool {
	return settingsruntime.NoaCompactionEnabled(s.store)
}

func (s *Reader) WebSearchOptions(state dto.WebSearchState) dto.WebSearchOptions {
	return settingsruntime.WebSearchOptions(s.profiles, state)
}
