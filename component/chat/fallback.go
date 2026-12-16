package chat

import (
	"strings"

	"github.com/Autumn-27/artex/common/dto"
)

// Parse only the original text. Expanded mentions are for the model alone.
func fallbackCommand(message string) dto.ChatFallback {
	m := strings.TrimSpace(message)
	lower := strings.ToLower(m)
	switch {
	case strings.HasPrefix(m, "意图") || strings.HasPrefix(lower, "intent"):
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(m, "意图"), "intent"))
		return dto.ChatFallback{Action: dto.ChatAddIntent, Text: text}
	case strings.HasPrefix(m, "提示") || strings.HasPrefix(lower, "hint"):
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(m, "提示"), "hint"))
		return dto.ChatFallback{Action: dto.ChatAddHint, Text: text}
	default:
		return dto.ChatFallback{Action: dto.ChatSummary}
	}
}
