package server

import (
	"context"
	"path/filepath"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/interceptruntime"
)

// These use cases retain the existing runtime owner during HTTP migration.
// Preparing before JSON decoding preserves task/deletion errors taking priority.
func (s *Server) prepareChat(_ context.Context, key string) (string, error) {
	t := s.m.ResolveTask(key)
	if t == nil {
		return "", apperrors.New(apperrors.NotFound, "no active task")
	}
	if s.engine.IsDeleting(t.ID) {
		return "", apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	return t.ID, nil
}

func (s *Server) sendChat(requestCtx context.Context, taskID string, req dto.ChatInput) (dto.ChatResult, error) {
	agentMessage, err := s.composeChatMentionMessage(requestCtx, req.Message)
	if err != nil {
		return dto.ChatResult{}, err
	}
	// Use the canonical ID captured before decoding, even if the active task changed.
	t, ok := s.m.Task(taskID)
	if !ok {
		return dto.ChatResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	// Admission is serialized with deletion's chat cancellation. Mark every chat
	// turn busy before its first activity/file write, including rule-mode turns.
	// If deletion wins the race, the second barrier check rejects this request.
	s.chatMu.Lock()
	if s.engine.IsDeleting(t.ID) {
		s.chatMu.Unlock()
		return dto.ChatResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	if s.chatBusy[t.ID] {
		s.chatMu.Unlock()
		return dto.ChatResult{}, apperrors.New(apperrors.Conflict, "主 Agent 正在处理上一条消息，请稍候")
	}
	runCtx, finish, admitted := s.m.users.Begin(s.ctx)
	if !admitted {
		s.chatMu.Unlock()
		return dto.ChatResult{}, apperrors.New(apperrors.Unavailable, "server is stopping")
	}
	ctx, cancel := context.WithCancelCause(runCtx)
	ctx = interceptruntime.WithReviewContext(ctx, "", dto.InterceptReviewBackground{Source: dto.InterceptBackgroundUserMessage, Text: req.Message})
	s.chatBusy[t.ID] = true
	s.chatCancel[t.ID] = cancel
	s.chatMu.Unlock()
	detached := false
	defer func() {
		if !detached {
			s.finishTaskChat(t.ID, cancel)
			finish()
		}
	}()

	// The turn belongs to whichever main-agent segment the user is chatting in (any
	// segment is interactive, like the top-level chat conversations). Stamp every
	// mainagent row with it so this turn's transcript + activity land in that segment.
	// Missing seg (older clients) falls back to the newest segment.
	mainSeg := 0
	if req.Seg != nil && *req.Seg >= 0 {
		mainSeg = *req.Seg
	} else {
		mainSeg, _ = t.Store.CurrentMainSeg()
	}
	segPtr := &mainSeg

	// Persist + broadcast the human turn so the 主 Agent 编排会话 survives page
	// reloads and updates live: the conversation lives in the activity stream as
	// worker="mainagent" (the per-task activity table, replayed via SSE). With
	// attachments, the activity's Detail carries {text, attachments} so the transcript
	// renders attachment cards.
	humanTurn := userActivityWithAttachments("mainagent", req.Message, req.Attachments)
	humanTurn.MainSeg = segPtr
	s.engine.emitActivity(t, humanTurn)
	var ma *agent.MainAgent
	if s.taskRuntimeAvailable(t, "mainagent") {
		ma = s.agentsForTask(t).main
	}
	if ma != nil {
		// Run the agent on a per-turn cancellable ctx (NOT r.Context()): the turn can
		// take minutes (multi-tool loop), and binding it to the request lifecycle meant
		// a page reload / proxy timeout cancelled it mid-run ("context canceled"). The
		// steps + final answer stream back live via SSE (worker="mainagent"), so the
		// handler returns immediately and the browser never needs to hold the request.
		detached = true
		go func() {
			defer finish()
			defer func() {
				s.finishTaskChat(t.ID, cancel)
			}()
			// emit every step (thinking/tool_use/tool_result/text/result) so the main
			// agent session shows its work live, like worker/planner. The final answer
			// is the captured "result" step — no separate reply emit (would duplicate).
			emit := func(rec db.Activity) {
				rec.MainSeg = segPtr
				s.engine.emitActivity(t, rec)
			}
			maTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
			resume := func() { s.reviveTask(t) } // set_goals 新增目标 → 把任务拉回 running
			// 把上传附件的【绝对路径】清单拼进发给 agent 的消息,它据此用 Read/Bash 打开文件。
			// taskDir = agent 的工作目录(CWD),与 chatUpload 落盘、ensureRunDir 一致。
			taskDir := filepath.Join(s.m.dir, "tasks", t.ID)
			agentMsg := composeAgentMessage(agentMessage, req.Attachments, taskDir)
			s.engine.BeginLLMCall(t.ID)
			_, err := ma.Chat(ctx, maTaskID, mainSeg, s.m.Assets(), t.Store, t.Goal, agentMsg, emit, t.Notify, resume, t.NotifyGoal, t.NotifyHint)
			s.engine.EndLLMCall(t.ID)
			if err != nil && ctx.Err() == nil {
				s.engine.emitActivity(t, db.Activity{Worker: "mainagent", Kind: "text", IsError: true, Summary: "（主 Agent 出错：" + err.Error() + "）", MainSeg: segPtr})
			}
		}()
		return dto.ChatResult{Accepted: true, Mode: "llm"}, nil
	}
	reply := s.fallbackChat(t, req.Message)
	s.engine.emitActivity(t, db.Activity{Worker: "mainagent", Kind: "text", Summary: reply, MainSeg: segPtr})
	return dto.ChatResult{Reply: reply, Mode: "rule"}, nil
}

func (s *Server) chatStatus(_ context.Context, key string) (bool, error) {
	t := s.m.ResolveTask(key)
	if t == nil {
		return false, apperrors.New(apperrors.NotFound, "task not found")
	}
	s.chatMu.Lock()
	running := s.chatBusy[t.ID]
	s.chatMu.Unlock()
	return running, nil
}

// stopTaskChat cancels the current main-agent turn; planner/workers are unaffected.
func (s *Server) stopTaskChat(_ context.Context, key string) (string, error) {
	t := s.m.ResolveTask(key)
	if t == nil {
		return "", apperrors.New(apperrors.NotFound, "task not found")
	}
	if !s.cancelTaskChat(t.ID, agent.AbortChatStoppedByUser) {
		return "idle", nil
	}
	return "stopping", nil
}
