package task

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/google/uuid"
)

// taskChat shares the engine's application lifetime, task handles and publisher.
type taskChat struct {
	scheduler *scheduler
	sessions  db.MainSessionStore
	assets    db.AssetStore

	mu      sync.Mutex
	turns   map[string]*chatTurn
	uploads map[string]func()
}

func newTaskChat(s *scheduler) *taskChat {
	return &taskChat{
		scheduler: s,
		sessions:  db.NewMainSessionStore(),
		assets:    db.NewAssetStore(),
	}
}

type chatTurn struct {
	chat    *taskChat
	task    taskstate.Handle
	ctx     context.Context
	cancel  context.CancelCauseFunc
	release func()
	once    sync.Once
}

func (c *taskChat) reserve(id string) (*chatTurn, error) {
	s := c.scheduler
	// DrainTask takes this same lock to cancel the turn. Once deletion has
	// started, it either observes this turn or we reject admission here.
	c.mu.Lock()
	defer c.mu.Unlock()
	task := s.Runs.Index.Exact(id)
	if task == nil || s.Runs.IsDeleting(id) {
		return nil, apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
	}
	if c.turns[id] != nil {
		return nil, apperrors.New(apperrors.Conflict, "主 Agent 正在处理上一条消息，请稍候")
	}
	parent, release, ok := s.Runs.Users.Begin(s.engine.appCtx)
	if !ok {
		return nil, apperrors.New(apperrors.Unavailable, "server is stopping")
	}
	ctx, cancel := context.WithCancelCause(parent)
	turn := &chatTurn{chat: c, task: task, ctx: ctx, cancel: cancel, release: release}
	if c.turns == nil {
		c.turns = make(map[string]*chatTurn)
	}
	c.turns[id] = turn
	return turn, nil
}

func (c *taskChat) Busy(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns[id] != nil
}

func (c *taskChat) Cancel(id string, cause error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	turn := c.turns[id]
	if turn == nil {
		return false
	}
	turn.cancel(cause)
	return true
}

func (t *chatTurn) finish() {
	t.once.Do(func() {
		t.cancel(apperrors.AbortChatTurnFinished)
		t.chat.mu.Lock()
		delete(t.chat.turns, t.task.TaskID())
		t.chat.mu.Unlock()
		t.release()
	})
}

func (c *taskChat) BeginUpload(id string) (string, bool) {
	release, ok := c.scheduler.Runs.BeginOperation(id)
	if !ok {
		return "", false
	}
	token := uuid.NewString()
	c.mu.Lock()
	if c.uploads == nil {
		c.uploads = make(map[string]func())
	}
	c.uploads[token] = release
	c.mu.Unlock()
	return token, true
}

// FinishUpload releases a task operation at most once, outside the chat lock.
func (c *taskChat) FinishUpload(token string) {
	c.mu.Lock()
	release := c.uploads[token]
	delete(c.uploads, token)
	c.mu.Unlock()
	if release != nil {
		release()
	}
}

// BeginTurn publishes the human message exactly once, while the task is busy.
// No request-owned context or mutable input is retained by the goroutine.
func (c *taskChat) BeginTurn(id string, submission dto.ChatSubmission) (dto.ChatResult, error) {
	turn, err := c.reserve(id)
	if err != nil {
		return dto.ChatResult{}, err
	}
	launched := false
	defer func() {
		if !launched {
			turn.finish()
		}
	}()

	info := turn.task.Info()
	in := submission.Input
	seg := 0
	if in.Seg != nil && *in.Seg >= 0 {
		seg = *in.Seg
	} else if c.sessions != nil {
		seg, _ = c.sessions.CurrentMainSeg(info.ExplorationID)
	}
	s := c.scheduler
	s.Events.Emit(info, userActivity(in, seg))
	main := s.engine.agents.mainAgent(turn.task)
	if main == nil {
		if s.Runs.Index.Exact(id) != turn.task {
			return dto.ChatResult{}, apperrors.New(apperrors.Conflict, "任务正在删除，无法发送新消息")
		}
		reply := c.ruleReply(info.ExplorationID, submission.Fallback)
		s.Events.Emit(info, dto.ActivityEvent{Worker: "mainagent", Kind: "text", Summary: reply, MainSeg: &seg})
		return dto.ChatResult{Reply: reply, Mode: "rule"}, nil
	}

	taskDir := filepath.Join(s.engine.agents.dir, "tasks", info.ID)
	message := agent.MessageWithAttachments(submission.AgentMessage, in.Attachments, taskDir)
	launched = true
	go turn.run(main, info, seg, in.Message, message)
	return dto.ChatResult{Accepted: true, Mode: "llm"}, nil
}

func userActivity(in dto.ChatInput, seg int) dto.ActivityEvent {
	event := dto.ActivityEvent{Worker: "mainagent", Kind: "user", Summary: in.Message, MainSeg: &seg}
	if len(in.Attachments) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": in.Message, "attachments": in.Attachments})
		event.Detail = string(blob)
	}
	return event
}

// Rule writes and summary reads remain best effort, under the same reservation.
func (c *taskChat) ruleReply(expID int64, command dto.ChatFallback) string {
	nodes := c.scheduler.Nodes
	switch command.Action {
	case dto.ChatAddIntent:
		_, _ = nodes.AddIntent(expID, map[string]any{"summary": command.Text}, 9, nil, "human")
		return "已注入一条高优先级意图：" + command.Text
	case dto.ChatAddHint:
		_, _ = nodes.AddNode(expID, db.KindHint, map[string]any{"text": command.Text}, 0, "active", "human", nil)
		return "已记录提示，规划者下次会读到：" + command.Text
	default:
		counts, _ := c.assets.CountsByType()
		assets := 0
		for _, count := range counts {
			assets += count
		}
		findings, _ := nodes.ListByKind(expID, db.KindFinding, 1000)
		frontier, _ := nodes.Frontier(expID, 1000)
		return fmt.Sprintf("（规则模式，未配置 LLM）当前态势：资产 %d，待领意图 %d，确认发现 %d。\n可用指令：以\"意图 ...\"注入意图，\"提示 ...\"给规划者提示。", assets, len(frontier), len(findings))
	}
}

type taskChatAgent interface {
	Chat(context.Context, int64, int, *agent.Blackboard, string, string, func(db.Activity), func(), func(), func([]string), func([]string)) (string, error)
}

func (t *chatTurn) run(main taskChatAgent, info dto.TaskInfo, seg int, original, message string) {
	defer t.finish()
	ctx := interceptruntime.WithReviewContext(t.ctx, "", dto.InterceptReviewBackground{
		Source: dto.InterceptBackgroundUserMessage, Text: original,
	})
	if err := t.call(ctx, main, info, seg, message); err != nil && ctx.Err() == nil {
		t.chat.scheduler.Events.Emit(info, dto.ActivityEvent{
			Worker: "mainagent", Kind: "text", IsError: true,
			Summary: "（主 Agent 出错：" + err.Error() + "）", MainSeg: &seg,
		})
	}
}

// The model call counter ends before the final error write. The busy marker
// and application slot remain held until run returns.
func (t *chatTurn) call(ctx context.Context, main taskChatAgent, info dto.TaskInfo, seg int, message string) error {
	s := t.chat.scheduler
	taskID, _ := strconv.ParseInt(info.ID, 10, 64)
	s.Runs.BeginLLMCall(info.ID)
	defer s.Runs.EndLLMCall(info.ID)
	_, err := main.Chat(ctx, taskID, seg, agent.NewBlackboard(info.ExplorationID), info.Goal, message,
		func(rec db.Activity) {
			rec.MainSeg = &seg
			s.Events.Emit(info, dto.ActivityEvent(rec))
		},
		t.task.Notify, func() { s.revive(t.task) }, t.task.NotifyGoal, t.task.NotifyHint)
	return err
}
