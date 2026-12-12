package server

import (
	"path/filepath"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/conversation"
)

// conversationRuntime forwards model resolution and execution only.
func (s *Server) conversationRuntime() legacy.Bindings {
	return legacy.Bindings{
		CheckModelFunc: func(c dto.Conversation) error {
			if s.resolveChatAgent(conversationRecord(c)) == nil {
				return apperrors.New(apperrors.Unavailable, s.chatUnavailableReason())
			}
			return nil
		},
		StartFunc: func(c dto.Conversation, msg string, atts []dto.ChatAttachment, original string) {
			key := s.convBusyKey(c.ID)
			baseDir := filepath.Join(s.m.dir, "sessions", key)
			s.runConversation(conversationRecord(c), composeAgentMessage(msg, atts, baseDir), original)
		},
	}
}

func conversationRecord(c dto.Conversation) *db.Conversation {
	return &db.Conversation{
		ID:           c.ID,
		AgentKey:     c.AgentKey,
		Title:        c.Title,
		LLMProfileID: c.LLMProfileID,
		Pinned:       c.Pinned,
		PinnedAt:     c.PinnedAt,
		CreatedAt:    c.CreatedAt,
		UpdatedAt:    c.UpdatedAt,
	}
}
