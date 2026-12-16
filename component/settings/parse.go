package settings

import (
	"strconv"
	"strings"

	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
)

const defaultNotifyDigestMinutes = 30

// parseNotifyDigestMinutes preserves the read-side fallback. Update validation
// separately enforces the allowed range for newly submitted values.
func parseNotifyDigestMinutes(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return defaultNotifyDigestMinutes
	}
	return n
}

func normalizeWebSearchBackend(raw string) string {
	return settingsruntime.WebSearchBackend(strings.TrimSpace(raw))
}
