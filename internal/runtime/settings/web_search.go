package settings

import (
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// WebSearchBackend preserves stored values verbatim, except for the empty
// value which selects the default backend. Trimming occurs only on updates.
func WebSearchBackend(raw string) string {
	if raw == "" {
		return "ddgs"
	}
	return raw
}

// webSearchEnabled resolves the effective switch without modifying stored keys.
func webSearchEnabled(enabled bool, backend, braveKey, tavilyKey string) bool {
	if !enabled {
		return false
	}
	switch backend {
	case "brave-free":
		return strings.TrimSpace(braveKey) != ""
	case "tavily":
		return strings.TrimSpace(tavilyKey) != ""
	default:
		return true
	}
}

// WebSearchOptions uses a detached shared-state snapshot. Only DeepSeek's
// credentials are resolved afresh from the active profile, as before.
func WebSearchOptions(profiles db.LLMStore, state dto.WebSearchState) dto.WebSearchOptions {
	backend := WebSearchBackend(state.WebSearchBackend)
	out := dto.WebSearchOptions{
		Enabled:  webSearchEnabled(state.WebSearchEnabled, backend, state.BraveKey, state.TavilyKey),
		Backend:  backend,
		BraveKey: state.BraveKey, TavilyKey: state.TavilyKey, Proxy: state.WebSearchProxy,
	}
	if state.WebSearchBackend == "deepseek" && profiles != nil {
		if profile, err := profiles.ActiveProfile(); err == nil && profile != nil {
			out.DeepSeekBaseURL, out.DeepSeekAPIKey, out.DeepSeekModel = profile.BaseURL, profile.APIKey, profile.Model
		}
	}
	return out
}
