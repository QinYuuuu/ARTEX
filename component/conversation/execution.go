package conversation

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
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
	if _, err := s.execution.Runner(c); err != nil {
		return err
	}
	if !s.turns.Acquire(c.ID) {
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
	s.launch(c, agentMessage, in.Attachments, &msg, false)
	return nil
}

// StartTurn begins one background turn without an HTTP request. The caller owns
// conversation creation and its persisted user record.
func (s *service) StartTurn(c dto.Conversation, in dto.ConversationTurn) {
	s.turns.MarkBusy(c.ID)
	s.launch(c, in.Message, in.Attachments, nil, false)
}

// RunTurn executes one background turn through completion. The trigger queue
// keeps its per-agent concurrency slot until the turn and its cleanup finish.
func (s *service) RunTurn(c dto.Conversation, in dto.ConversationTurn) {
	s.turns.MarkBusy(c.ID)
	s.launch(c, in.Message, in.Attachments, nil, true)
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

func (s *service) launch(c dto.Conversation, message string, attachments []dto.ChatAttachment, original *string, wait bool) {
	ctx := interceptruntime.WithConvID(s.ctx, c.ID)
	if original != nil {
		ctx = interceptruntime.WithReviewContext(ctx, "", dto.InterceptReviewBackground{
			Source: dto.InterceptBackgroundUserMessage, Text: *original,
		})
	}
	execute := func(runCtx context.Context) {
		s.executeTurn(runCtx, c, message, attachments)
	}
	if wait {
		s.turns.Run(ctx, s.execution, c.ID, execute)
		return
	}
	s.turns.Start(ctx, s.execution, c.ID, execute)
}

// executeTurn keeps the original single-turn order: retest sealing, model
// resolution, execution parameters, model call, error record and touch.
func (s *service) executeTurn(ctx context.Context, c dto.Conversation, message string, attachments []dto.ChatAttachment) {
	finishStatus, finishReason := "failed", "复测未能启动"
	if c.AgentKey == db.FindingRetestAgentKey && s.retests != nil {
		// Read without the run cancellation so an immediate stop still seals pending.
		r, err := s.retests.FindingRetestForConversation(context.Background(), c.ID)
		if err != nil {
			// The sealing defer below needs r.ID, which we do not have here. Seal by
			// conversation instead, otherwise the row stays 'pending' forever.
			log.Printf("[conv %d] load retest: %v", c.ID, err)
			if err := s.retests.FailPendingRetestForConversation(c.ID, "复测状态读取失败，请重新发起"); err != nil {
				log.Printf("[conv %d] seal retest: %v", c.ID, err)
			}
			return
		}
		if r != nil && r.Status == "pending" {
			defer func() {
				if ctx.Err() != nil {
					finishStatus, finishReason = "stopped", "复测已停止或服务已关闭"
				}
				s.finishRetest(r.ID, finishStatus, finishReason)
			}()
			if ctx.Err() != nil {
				return
			}
			started, err := s.retests.StartFindingRetest(ctx, r.ID)
			if err != nil {
				finishReason = err.Error()
				return
			}
			if !started {
				return
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	runner, err := s.execution.Runner(c)
	if err != nil {
		finishReason = err.Error()
		return
	}
	maxTurns, runSeconds, webSearch := s.executionParams(c.AgentKey)
	sessionID := conversationSessionID(c.ID)
	emit := func(rec convruntime.Activity) {
		if s.store == nil {
			return
		}
		if _, err := s.store.AppendConvActivity(c.ID, conversationActivity(rec)); err != nil {
			log.Printf("[conv %d] append activity failed: %v", c.ID, err)
		}
	}
	// On a manual stop ctx is cancelled; the agent already emits a clean "已手动停止"
	// step, so skip the raw-error entry — only surface genuine failures.
	if err := runner.Chat(ctx, c.AgentKey, sessionID, message, attachments, maxTurns,
		time.Duration(runSeconds)*time.Second, webSearch, emit); err != nil {
		finishReason = err.Error()
		if ctx.Err() == nil && s.store != nil {
			_, _ = s.store.AppendConvActivity(c.ID, db.Activity{Worker: c.AgentKey, Kind: "text", IsError: true,
				Summary: "（出错：" + err.Error() + "）", Detail: err.Error()})
		}
	} else {
		finishStatus, finishReason = "completed", ""
	}
	if s.store != nil {
		_ = s.store.TouchConversation(c.ID)
	}
}

// executionParams reads the per-agent turn budget once, preserving the previous
// fallbacks: 0 turns and false web search on error, 1200 seconds on error.
func (s *service) executionParams(agentKey string) (maxTurns, runSeconds int, webSearch bool) {
	runSeconds = 1200
	if s.store == nil {
		return 0, runSeconds, false
	}
	a, err := s.agents.GetAgentByKey(agentKey)
	if err != nil || a == nil {
		return 0, runSeconds, false
	}
	return a.MaxTurns, a.RunSecs, a.WebSearch
}

func (s *service) finishRetest(id int64, status, reason string) {
	if err := s.retests.FinishFindingRetest(id, status, reason); err != nil {
		log.Printf("[retest %d] finish: %v", id, err)
	}
}

// conversationSessionID is the transcript and working-directory key for a thread.
func conversationSessionID(id int64) string {
	return "conv-" + strconv.FormatInt(id, 10)
}

func conversationActivity(a convruntime.Activity) db.Activity {
	return db.Activity{
		Worker:           a.Worker,
		Kind:             a.Kind,
		Tool:             a.Tool,
		ToolUseID:        a.ToolUseID,
		IsError:          a.IsError,
		Summary:          a.Summary,
		Detail:           a.Detail,
		InputTokens:      a.InputTokens,
		OutputTokens:     a.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens,
	}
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
