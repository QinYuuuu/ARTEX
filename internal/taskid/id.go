// Package taskid normalizes task identifiers shared by legacy and migrated endpoints.
package taskid

import (
	"strconv"
	"strings"
)

type Parsed struct {
	ID    string
	Valid bool
}

func Canonical(raw string) (string, bool) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return "", false
	}
	return strconv.FormatInt(n, 10), true
}

// NormalizeBatch trims and de-duplicates IDs while retaining invalid values
// for per-item errors. The first occurrence determines response order.
func NormalizeBatch(raw []string) []Parsed {
	seen := map[string]bool{}
	seenInvalid := map[string]bool{}
	taskIDs := make([]Parsed, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		id, valid := Canonical(trimmed)
		if !valid {
			if seenInvalid[trimmed] {
				continue
			}
			seenInvalid[trimmed] = true
			taskIDs = append(taskIDs, Parsed{ID: trimmed})
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		taskIDs = append(taskIDs, Parsed{ID: id, Valid: true})
	}
	return taskIDs
}
