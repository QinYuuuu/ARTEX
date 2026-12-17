package conversation

import (
	"context"
	"encoding/json"
	"log"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/textpreview"
)

// Send validates and records one human turn, then runs it in the background.
// Reference preparation, model precheck, admission and persistence keep their
// existing order; the turn itself is detached from the HTTP request.
func (s *service) Send(ctx context.Context, c dto.Conversation, in dto.ChatInput) error {
	msg := strings.TrimSpace(in.Message)
	if msg == "" && len(in.Attachments) == 0 {
		return apperrors.New(apperrors.Invalid, "消息不能为空")
	}
	// Reference preparation keeps the existing application context; request
	// cancellation must not change the lifetime of a detached conversation turn.
	agentMessage, err := s.mentions.Compose(s.ctx, msg)
	if err != nil {
		return err
	}
	// The precheck and the detached turn both resolve through the same agent cache.
	reserved, err := s.turns.Reserve(c)
	if err != nil {
		return err
	}
	if !reserved {
		return apperrors.New(apperrors.Conflict, "该会话正在处理上一条消息，请稍候")
	}
	ua := db.Activity{Worker: c.AgentKey, Kind: "user", Summary: textpreview.FirstLine(msg, 200), Detail: msg}
	if len(in.Attachments) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": msg, "attachments": in.Attachments})
		ua.Detail = string(blob)
	}
	// Preserve best-effort persistence and its order before starting the run.
	if _, err := s.store.AppendConvActivity(c.ID, ua); err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	if c.Title == "" || c.Title == "新对话" {
		title := textpreview.FirstLine(msg, 40)
		if title == "" {
			title = "附件消息"
		}
		_ = s.store.RenameConversation(c.ID, title)
	}
	_ = s.store.TouchConversation(c.ID)
	// The human text marks the turn as a user message for intercept review,
	// even when the message only carries attachments.
	s.turns.StartUser(c, dto.ConversationTurn{Message: agentMessage, Attachments: in.Attachments}, msg)
	return nil
}

// StartTurn begins one background turn without an HTTP request. The caller owns
// conversation creation and its persisted user record.
func (s *service) StartTurn(c dto.Conversation, in dto.ConversationTurn) {
	s.turns.StartTurn(c, in)
}
