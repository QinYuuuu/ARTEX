package server

import (
	"context"
	"path/filepath"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	conversationcomponent "github.com/Autumn-27/artex/component/conversation"
	"github.com/Autumn-27/artex/db"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
)

// conversationExecution supplies the live chat runner to the conversation
// component while the runtime owner keeps the agent cache and model resolution.
func (s *Server) conversationExecution() convruntime.Execution {
	return conversationExecution{s: s}
}

type conversationExecution struct{ s *Server }

// Begin shares the application lifecycle admission with background turns.
func (e conversationExecution) Begin(parent context.Context) (context.Context, func(), bool) {
	return e.s.m.users.Begin(parent)
}

// Runner resolves the existing per-conversation ChatAgent without adding a
// second model cache.
func (e conversationExecution) Runner(c dto.Conversation) (convruntime.ChatRunner, error) {
	chat := e.s.resolveChatAgent(conversationRecord(c))
	if chat == nil {
		return nil, apperrors.New(apperrors.Unavailable, e.s.chatUnavailableReason())
	}
	return conversationRunner{server: e.s, chat: chat}, nil
}

type conversationRunner struct {
	server *Server
	chat   *agent.ChatAgent
}

func (r conversationRunner) Chat(ctx context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
	maxTurns int, maxDuration time.Duration, webSearch bool, emit func(convruntime.Activity)) error {
	baseDir := filepath.Join(r.server.m.dir, "sessions", sessionID)
	_, err := r.chat.Chat(ctx, agentKey, sessionID, composeAgentMessage(message, attachments, baseDir),
		maxTurns, maxDuration, webSearch, func(rec db.Activity) {
			emit(convruntime.Activity{
				Worker:           rec.Worker,
				Kind:             rec.Kind,
				Tool:             rec.Tool,
				ToolUseID:        rec.ToolUseID,
				IsError:          rec.IsError,
				Summary:          rec.Summary,
				Detail:           rec.Detail,
				InputTokens:      rec.InputTokens,
				OutputTokens:     rec.OutputTokens,
				CacheReadTokens:  rec.CacheReadTokens,
				CacheWriteTokens: rec.CacheWriteTokens,
			})
		})
	return err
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

func conversationDTO(c *db.Conversation) dto.Conversation {
	return dto.Conversation{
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

// conversationService constructs the background turn entry point once. The
// Router creates its own stateless component from the same runtime bindings.
func (s *Server) conversationService() (component.Conversation, error) {
	if s.apiConfig == nil {
		return nil, apperrors.New(apperrors.Unavailable, "conversation runtime is not initialized")
	}
	s.conversationOnce.Do(func() {
		s.conversation, s.conversationErr = conversationcomponent.New(s.apiConfig)
	})
	return s.conversation, s.conversationErr
}
