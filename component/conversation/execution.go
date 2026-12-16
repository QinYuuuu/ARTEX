package conversation

import (
	"context"
	"encoding/json"
	"log"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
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
	ua := db.Activity{Worker: c.AgentKey, Kind: "user", Summary: firstLine(msg, 200), Detail: msg}
	if len(in.Attachments) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": msg, "attachments": in.Attachments})
		ua.Detail = string(blob)
	}
	// Preserve best-effort persistence and its order before starting the run.
	if _, err := s.store.AppendConvActivity(c.ID, ua); err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	if c.Title == "" || c.Title == "新对话" {
		title := firstLine(msg, 40)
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

// RunTurn executes one background turn through completion. The trigger queue
// keeps its per-agent concurrency slot until the turn and its cleanup finish.
func (s *service) RunTurn(c dto.Conversation, in dto.ConversationTurn) {
	s.turns.RunTurn(c, in)
}

// RunNew creates a conversation for agentKey, records its user turn and runs it
// synchronously through cleanup. Background trigger callers use it so the
// conversation record and its turn keep a single implementation here.
func (s *service) RunNew(agentKey, title, message string) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	c, err := s.store.CreateConversation(agentKey, firstLine(title, 60), nil)
	if err != nil {
		return err
	}
	ua := db.Activity{Worker: agentKey, Kind: "user", Summary: firstLine(message, 200), Detail: message}
	if _, err := s.store.AppendConvActivity(c.ID, ua); err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	s.RunTurn(conversation(c), dto.ConversationTurn{Message: message})
	return nil
}

func firstLine(s string, limit int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > limit {
		s = string([]rune(s)[:limit]) + "…"
	}
	return s
}
