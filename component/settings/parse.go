package settings

import (
	"strconv"
	"strings"
)

const (
	defaultWebSearchBackend    = "ddgs"
	defaultNotifyDigestMinutes = 30
)

// parseNotifyDigestMinutes preserves the read-side fallback. Update validation
// separately enforces the allowed range for newly submitted values.
func parseNotifyDigestMinutes(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return defaultNotifyDigestMinutes
	}
	return n
}

// parseWebSearchBackend preserves stored values verbatim, except for the empty
// value which selects the default backend. Trimming occurs only on updates.
func parseWebSearchBackend(raw string) string {
	if raw == "" {
		return defaultWebSearchBackend
	}
	return raw
}

func normalizeWebSearchBackend(raw string) string {
	return parseWebSearchBackend(strings.TrimSpace(raw))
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
