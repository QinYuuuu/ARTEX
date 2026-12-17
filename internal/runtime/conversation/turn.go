package conversation

import (
	"context"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	"github.com/Autumn-27/artex/internal/textpreview"
)

// Runtime owns model admission, execution and cleanup for one application.
type Runtime interface {
	Running([]int64) map[int64]bool
	Cancel(int64, error) bool
	Reserve(dto.Conversation) (bool, error)
	StartUser(dto.Conversation, dto.ConversationTurn, string)
	StartTurn(dto.Conversation, dto.ConversationTurn)
	RunNew(agentKey, title, message string) error
}

// Reserve checks the same model cache used by the worker before the component
// records a user message. StartUser consumes that reservation after the writes.
func (s *binding) Reserve(c dto.Conversation) (bool, error) {
	if _, err := s.execution.Runner(c); err != nil {
		return false, err
	}
	return s.acquire(c.ID), nil
}

func (s *binding) StartUser(c dto.Conversation, in dto.ConversationTurn, original string) {
	s.launch(c, in, &original, false)
}

// StartTurn starts a background turn after the caller has persisted the
// conversation and its initial user message.
func (s *binding) StartTurn(c dto.Conversation, in dto.ConversationTurn) {
	s.markBusy(c.ID)
	s.launch(c, in, nil, false)
}

// RunNew keeps the trigger slot occupied through conversation creation, the
// best-effort user record, synchronous model execution and final persistence.
func (s *binding) RunNew(agentKey, title, message string) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	c, err := s.store.CreateConversation(agentKey, textpreview.FirstLine(title, 60), nil)
	if err != nil {
		return err
	}
	ua := db.Activity{Worker: agentKey, Kind: "user", Summary: textpreview.FirstLine(message, 200), Detail: message}
	if _, err := s.store.AppendConvActivity(c.ID, ua); err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	s.runTurn(dto.Conversation(*c), dto.ConversationTurn{Message: message})
	return nil
}

func (s *binding) runTurn(c dto.Conversation, in dto.ConversationTurn) {
	s.markBusy(c.ID)
	s.launch(c, in, nil, true)
}

func (s *binding) launch(c dto.Conversation, in dto.ConversationTurn, original *string, wait bool) {
	in.Attachments = slices.Clone(in.Attachments)
	if c.LLMProfileID != nil {
		id := *c.LLMProfileID
		c.LLMProfileID = &id
	}
	ctx := interceptruntime.WithConvID(s.ctx, c.ID)
	if original != nil {
		ctx = interceptruntime.WithReviewContext(ctx, "", dto.InterceptReviewBackground{
			Source: dto.InterceptBackgroundUserMessage, Text: *original,
		})
	}
	execute := func(runCtx context.Context) {
		s.executeTurn(runCtx, c, in.Message, in.Attachments)
	}
	if wait {
		s.run(ctx, s.execution, c.ID, execute)
		return
	}
	s.start(ctx, s.execution, c.ID, execute)
}

// executeTurn keeps the original single-turn order: retest sealing, model
// resolution, execution parameters, model call, error record and touch.
func (s *binding) executeTurn(ctx context.Context, c dto.Conversation, message string, attachments []dto.ChatAttachment) {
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
	emit := func(rec Activity) {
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
func (s *binding) executionParams(agentKey string) (maxTurns, runSeconds int, webSearch bool) {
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

func (s *binding) finishRetest(id int64, status, reason string) {
	if err := s.retests.FinishFindingRetest(id, status, reason); err != nil {
		log.Printf("[retest %d] finish: %v", id, err)
	}
}

// conversationSessionID is the transcript and working-directory key for a thread.
func conversationSessionID(id int64) string {
	return "conv-" + strconv.FormatInt(id, 10)
}

func conversationActivity(a Activity) db.Activity {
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
