package chat

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestFallbackCommand(t *testing.T) {
	for _, tt := range []struct {
		raw  string
		want dto.ChatFallback
	}{
		{"  意图   x  ", dto.ChatFallback{Action: dto.ChatAddIntent, Text: "x"}},
		{"intent x", dto.ChatFallback{Action: dto.ChatAddIntent, Text: "x"}},
		{"提示 x", dto.ChatFallback{Action: dto.ChatAddHint, Text: "x"}},
		{" hint x ", dto.ChatFallback{Action: dto.ChatAddHint, Text: "x"}},
		{"当前进度", dto.ChatFallback{Action: dto.ChatSummary}},
	} {
		t.Run(tt.raw, func(t *testing.T) {
			require.Equal(t, tt.want, fallbackCommand(tt.raw))
		})
	}
}
