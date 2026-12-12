package server

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/agent"
	chathandler "github.com/Autumn-27/artex/api/handler/chat"
	"github.com/Autumn-27/artex/api/handler/conversation"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/stretchr/testify/require"
)

type conversationDeleteItem = dto.ConversationDeleteItem

func chatHandlerForTest(t *testing.T, s *Server) *chathandler.Handler {
	t.Helper()
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	h, err := chathandler.New(cfg, s.m.dir)
	require.NoError(t, err)
	return h
}

func startChatForTest(t *testing.T, s *Server, id string, cancel context.CancelCauseFunc) {
	t.Helper()
	require.NoError(t, s.chatTurns.WithLock(func(turns *chatruntime.Locked) error {
		turns.Start(id, cancel)
		return nil
	}))
}

func (s *Server) finishTaskChat(taskID string, cancel context.CancelCauseFunc) {
	s.chatTurns.Finish(taskID, cancel, agent.AbortChatTurnFinished)
}

func (s *Server) conversationHandlerForTest() *conversation.Handler {
	cfg, err := s.httpConfig()
	if err != nil {
		panic(err)
	}
	h, err := conversation.New(cfg)
	if err != nil {
		panic(err)
	}
	return h
}
