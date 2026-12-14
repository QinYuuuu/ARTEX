package llm

import (
	"context"
	"path/filepath"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
)

// ConversationExecution borrows model resources and application admission. Models
// points to the owner's execution slot so binding may precede its initialization;
// it does not copy an uninitialized slot or create a separate model cache.
type ConversationExecution struct {
	convruntime.Admission
	Models *Execution
}

var _ convruntime.Execution = ConversationExecution{}

// Runner resolves the existing per-conversation ChatAgent without adding a
// second model cache.
func (e ConversationExecution) Runner(c dto.Conversation) (convruntime.ChatRunner, error) {
	chat := e.Models.ResolveChat(c.AgentKey, c.LLMProfileID)
	if chat == nil {
		return nil, apperrors.New(apperrors.Unavailable, e.Models.ChatUnavailableReason())
	}
	return conversationRunner{dir: e.Models.Dir, chat: chat}, nil
}

type conversationAgent interface {
	Chat(context.Context, string, string, string, int, time.Duration, bool, func(db.Activity)) (string, error)
}

type conversationRunner struct {
	dir  string
	chat conversationAgent
}

func (r conversationRunner) Chat(ctx context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
	maxTurns int, maxDuration time.Duration, webSearch bool, emit func(convruntime.Activity)) error {
	baseDir := filepath.Join(r.dir, "sessions", sessionID)
	_, err := r.chat.Chat(ctx, agentKey, sessionID, agent.MessageWithAttachments(message, attachments, baseDir),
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
