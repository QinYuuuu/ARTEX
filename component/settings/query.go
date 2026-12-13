package settings

import (
	"context"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) webSearch() (bool, string, string, string, string) {
	state := s.searchState.Snapshot()
	backend := state.WebSearchBackend
	if backend == "" {
		backend = defaultWebSearchBackend
	}
	return state.WebSearchEnabled, backend, state.BraveKey, state.TavilyKey, state.WebSearchProxy
}

func (s *service) Get(context.Context) (dto.Settings, error) {
	if s.store == nil {
		return dto.Settings{}, apperrors.New(apperrors.Unavailable, "database unavailable")
	}
	on, backend, braveKey, tavilyKey, proxy := s.webSearch()
	pyStored, _, _ := s.store.GetSetting(settingPythonInterp)
	concOn, concLimit := s.concurrencyLimit()
	if concLimit == 0 {
		concLimit = defaultConcurrencyLimit
	}
	state := s.runtime.Snapshot()
	base, _, _ := s.store.GetSetting(settingNotifyPublicBaseURL)
	digest := notifyDefaultDigestMinutes
	if v, ok, _ := s.store.GetSetting(settingNotifyDigestMinutes); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			digest = n
		}
	}
	return dto.Settings{
		TrafficCapture:      state.TrafficCapture,
		AgentTrafficBinding: s.store.GetBool(settingAgentTrafficBinding, false),
		LLMRecord:           s.models.RecordingEnabled(),
		WebSearchEnabled:    on, WebSearchBackend: backend,
		BraveKeySet:    strings.TrimSpace(braveKey) != "",
		TavilyKeySet:   strings.TrimSpace(tavilyKey) != "",
		WebSearchProxy: proxy, GlobalProxy: state.GlobalProxy,
		PythonInterpreter: strings.TrimSpace(pyStored), Workers: s.workers(),
		ConcurrencyEnabled: concOn, ConcurrencyLimit: concLimit,
		LLMPoolEnabled:           s.store.GetBool(settingLLMPoolOn, false),
		LLMPoolBindFallback:      s.store.GetBool(settingLLMPoolBindFallback, false),
		ConstraintsInjectPlanner: s.store.GetBool(settingConstraintsInjectPlanner, true),
		ConstraintsInjectWorker:  s.store.GetBool(settingConstraintsInjectWorker, true),
		NoaCompaction:            s.store.GetBool(settingNoaCompaction, false),
		NotifyEnabled:            s.store.GetBool(settingNotifyEnabled, true),
		NotifyBaseURL:            base, NotifyDigestMins: digest,
	}, nil
}
