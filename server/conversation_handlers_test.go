package server

import (
	"github.com/Autumn-27/artex/api/handler/conversation"
	"github.com/Autumn-27/artex/common/dto"
)

const maxConversationTitleRunes = 200
const maxConversationRequestBytes = 64 << 10

type conversationListItem = dto.ConversationListItem
type conversationDeleteItem = dto.ConversationDeleteItem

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
