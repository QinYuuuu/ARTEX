package server

import (
	"errors"
	"path/filepath"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/conversation"
	"github.com/Autumn-27/artex/sidequestion"
)

// conversationRuntime borrows the same lock, busy markers, cancellation handles
// and runner used by task chat and the trigger queue. No second registry exists.
func (s *Server) conversationRuntime() legacy.Bindings {
	return legacy.Bindings{
		RunningFunc: func(ids []int64) map[int64]bool {
			s.chatMu.Lock()
			defer s.chatMu.Unlock()
			out := make(map[int64]bool, len(ids))
			for _, id := range ids {
				out[id] = s.chatBusy[s.convBusyKey(id)]
			}
			return out
		},
		ProfileReadyFunc: func(id int64) bool { _, ok := s.loadProfileConfig(id); return ok },
		PrepareMessageFunc: func(c dto.Conversation, msg string) (string, error) {
			message, err := composeChatMentionMessage(s.m.pg, msg)
			if err != nil {
				var inputErr *chatMentionInputError
				if errors.As(err, &inputErr) {
					return "", apperrors.New(apperrors.Invalid, err.Error())
				}
				return "", err
			}
			if s.resolveChatAgent(conversationRecord(c)) == nil {
				return "", apperrors.New(apperrors.Unavailable, s.chatUnavailableReason())
			}
			return message, nil
		},
		AcquireFunc: func(id int64) bool {
			s.chatMu.Lock()
			defer s.chatMu.Unlock()
			key := s.convBusyKey(id)
			if s.chatBusy[key] {
				return false
			}
			s.chatBusy[key] = true
			return true
		},
		CancelFunc:     s.cancelConversation,
		CancelSideFunc: func(id int64) { s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == id }) },
		StartFunc: func(c dto.Conversation, msg string, atts []dto.ChatAttachment, original string) {
			key := s.convBusyKey(c.ID)
			baseDir := filepath.Join(s.m.dir, "sessions", key)
			s.runConversation(conversationRecord(c), composeAgentMessage(msg, atts, baseDir), key, original)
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

func (s *Server) cancelConversation(id int64) bool {
	s.chatMu.Lock()
	cancel := s.chatCancel[s.convBusyKey(id)]
	s.chatMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel(agent.AbortChatStoppedByUser)
	return true
}
