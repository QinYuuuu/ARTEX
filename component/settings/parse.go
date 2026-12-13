package settings

import (
	"strconv"
	"strings"
)

const (
	defaultWorkers             = 3
	defaultConcurrencyLimit    = 5
	defaultWebSearchBackend    = "ddgs"
	defaultNotifyDigestMinutes = 30
)

func parseWorkers(raw string) int { return positiveSetting(raw, defaultWorkers) }

// parseConcurrencyEnabled intentionally differs from ordinary boolean settings:
// surrounding whitespace is allowed, but "1" does not enable concurrency limits.
func parseConcurrencyEnabled(raw string) bool { return strings.TrimSpace(raw) == "true" }

func parseConcurrencyLimit(raw string) int {
	return positiveSetting(raw, defaultConcurrencyLimit)
}

// parseNotifyDigestMinutes preserves the read-side fallback. Update validation
// separately enforces the allowed range for newly submitted values.
func parseNotifyDigestMinutes(raw string) int {
	return positiveSetting(raw, defaultNotifyDigestMinutes)
}

func positiveSetting(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return fallback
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
