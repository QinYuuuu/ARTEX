package chat

import (
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestSendSubmitsOnceAndReturnsRuntimeResult(t *testing.T) {
	for _, result := range []dto.ChatResult{
		{Accepted: true, Mode: "llm"},
		{Reply: "已记录提示，规划者下次会读到：x", Mode: "rule"},
	} {
		t.Run(result.Mode, func(t *testing.T) {
			chat := mockruntime.NewMockTaskChat(t)
			s := &service{chat: chat}
			in := dto.ChatInput{
				Message: "提示 x", Seg: new(0),
				Attachments: []dto.ChatAttachment{{Name: "a.txt", Path: "uploads/a.txt", Size: 3}},
			}
			chat.EXPECT().BeginTurn("7", dto.ChatSubmission{
				Input: in, AgentMessage: "expanded", Fallback: dto.ChatFallback{Action: dto.ChatAddHint, Text: "x"},
			}).Return(result, nil).Once()
			out, err := s.Send(t.Context(), "7", in, "expanded")
			require.NoError(t, err)
			require.Equal(t, result, out)
		})
	}
}

func TestSendPreservesAdmissionErrors(t *testing.T) {
	chat := mockruntime.NewMockTaskChat(t)
	s := &service{chat: chat}
	in := dto.ChatInput{Message: "hi"}
	for _, failure := range []error{
		apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息"),
		apperrors.New(apperrors.Conflict, "主 Agent 正在处理上一条消息，请稍候"),
		apperrors.New(apperrors.Unavailable, "server is stopping"),
	} {
		chat.EXPECT().BeginTurn("7", dto.ChatSubmission{Input: in, AgentMessage: "hi"}).Return(dto.ChatResult{}, failure).Once()
		out, err := s.Send(t.Context(), "7", in, "hi")
		require.ErrorIs(t, err, failure)
		require.Empty(t, out)
	}
}
