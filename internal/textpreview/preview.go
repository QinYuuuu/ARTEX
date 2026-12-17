// Package textpreview formats bounded text for conversation records and trigger messages.
package textpreview

import (
	"fmt"
	"strings"
)

// FirstLine trims whitespace and caps the first line at limit runes.
func FirstLine(s string, limit int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > limit {
		s = string([]rune(s)[:limit]) + "…"
	}
	return s
}

// WithLength caps s to max runes, appending an ellipsis + original length when cut.
func WithLength(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + fmt.Sprintf("…(已截断,共 %d 字)", len(r))
}
