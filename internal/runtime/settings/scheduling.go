package settings

import (
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
)

const (
	WorkersKey            = "workers"
	ConcurrencyEnabledKey = "task_concurrency_enabled"
	ConcurrencyLimitKey   = "task_concurrency_limit"

	DefaultConcurrencyLimit = 5
	defaultWorkers          = 3
)

// Workers reads the current pool size when a task starts.
func Workers(store db.SettingsStore) int {
	if store == nil {
		return defaultWorkers
	}
	v, ok, err := store.GetSetting(WorkersKey)
	if err != nil || !ok {
		return defaultWorkers
	}
	return positiveSetting(v, defaultWorkers)
}

// ConcurrencyLimit reads the switch on every admission and reconciliation.
// Only a trimmed "true" enables the limit. GetBool also accepts "1".
func ConcurrencyLimit(store db.SettingsStore) (bool, int) {
	if store == nil {
		return false, 0
	}
	on, _, _ := store.GetSetting(ConcurrencyEnabledKey)
	if strings.TrimSpace(on) != "true" {
		return false, 0
	}
	v, ok, _ := store.GetSetting(ConcurrencyLimitKey)
	if !ok {
		return true, DefaultConcurrencyLimit
	}
	return true, positiveSetting(v, DefaultConcurrencyLimit)
}

func positiveSetting(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return fallback
	}
	return n
}
