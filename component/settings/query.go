package settings

import (
	"context"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) webSearch() (bool, string, string, string, string) {
	state := s.state.Snapshot()
	return state.WebSearchEnabled, parseWebSearchBackend(state.WebSearchBackend), state.BraveKey, state.TavilyKey, state.WebSearchProxy
}

func (s *service) Get(context.Context) (dto.Settings, error) {
	if s.store == nil {
		return dto.Settings{}, apperrors.New(apperrors.Unavailable, "database unavailable")
	}
	bound, err := s.withRuntime()
	if err != nil {
		return dto.Settings{}, err
	}
	s = bound
	on, backend, braveKey, tavilyKey, proxy := s.webSearch()
	pyStored, _, _ := s.store.GetSetting(settingPythonInterp)
	concOn, concLimit := s.ConcurrencyLimit()
	if concLimit == 0 {
		concLimit = defaultConcurrencyLimit
	}
	state := s.state.RuntimeSnapshot()
	base, _, _ := s.store.GetSetting(settingNotifyPublicBaseURL)
	digest := defaultNotifyDigestMinutes
	if v, ok, _ := s.store.GetSetting(settingNotifyDigestMinutes); ok {
		digest = parseNotifyDigestMinutes(v)
	}
	return dto.Settings{
		TrafficCapture:      state.TrafficCapture,
		AgentTrafficBinding: s.store.GetBool(settingAgentTrafficBinding, false),
		LLMRecord:           s.models.RecordingEnabled(),
		WebSearchEnabled:    on, WebSearchBackend: backend,
		BraveKeySet:    strings.TrimSpace(braveKey) != "",
		TavilyKeySet:   strings.TrimSpace(tavilyKey) != "",
		WebSearchProxy: proxy, GlobalProxy: state.GlobalProxy,
		PythonInterpreter: strings.TrimSpace(pyStored), Workers: s.Workers(),
		ConcurrencyEnabled: concOn, ConcurrencyLimit: concLimit,
		LLMPoolEnabled:           s.store.GetBool(settingLLMPoolOn, false),
		LLMPoolBindFallback:      s.store.GetBool(settingLLMPoolBindFallback, false),
		ConstraintsInjectPlanner: s.store.GetBool(settingConstraintsInjectPlanner, true),
		ConstraintsInjectWorker:  s.store.GetBool(settingConstraintsInjectWorker, true),
		NoaCompaction:            s.NoaCompactionEnabled(),
		NotifyEnabled:            s.store.GetBool(settingNotifyEnabled, true),
		NotifyBaseURL:            base, NotifyDigestMins: digest,
	}, nil
}
