package task

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func chatFixture(t *testing.T) (*scheduler, taskstate.Handle) {
	t.Helper()
	task := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})
	s, _, _ := admissionFixture(t, task)
	s.engine.chat = &taskChat{scheduler: s}
	s.engine.agents = &agentCache{dir: t.TempDir(), models: &testModels{}}
	return s, task
}

func TestChatAdmissionAndCancellation(t *testing.T) {
	s, _ := chatFixture(t)
	chat := s.engine.chat.(*taskChat)
	require.True(t, s.Runs.Index.SelectActive("7"))
	for _, id := range []string{"", "active", "missing"} {
		_, err := chat.reserve(id)
		require.EqualError(t, err, "任务正在删除，无法发送新消息")
	}
	require.False(t, chat.Busy("7"))
	require.False(t, chat.Cancel("7", context.Canceled))
	var wg sync.WaitGroup
	accepted := make(chan *chatTurn, 16)
	for range cap(accepted) {
		wg.Go(func() {
			turn, err := chat.reserve("7")
			if err == nil {
				accepted <- turn
			} else if err.Error() != "主 Agent 正在处理上一条消息，请稍候" {
				t.Errorf("unexpected rejection: %v", err)
			}
		})
	}
	wg.Wait()
	close(accepted)
	count := len(accepted)
	var first *chatTurn
	for turn := range accepted {
		t.Cleanup(turn.finish)
		first = turn
	}
	require.Equal(t, 1, count)
	require.True(t, chat.Cancel("7", apperrors.AbortChatStoppedByUser))
	require.ErrorIs(t, context.Cause(first.ctx), apperrors.AbortChatStoppedByUser)
	require.True(t, chat.Busy("7"))
	_, err := chat.reserve("7")
	require.EqualError(t, err, "主 Agent 正在处理上一条消息，请稍候")
	first.finish()
	require.False(t, chat.Busy("7"))
	require.False(t, chat.Cancel("7", context.Canceled))
	require.ErrorIs(t, context.Cause(first.ctx), apperrors.AbortChatStoppedByUser)
	next, err := chat.reserve("7")
	require.NoError(t, err)
	defer next.finish()
	first.finish()
	require.True(t, chat.Busy("7"), "a stale finish cannot clear the next turn")
	next.finish()
	require.ErrorIs(t, context.Cause(next.ctx), apperrors.AbortChatTurnFinished)
	s.Runs.Users.Wait()
	_, err = chat.reserve("7")
	require.EqualError(t, err, "server is stopping")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
	require.False(t, chat.Busy("7"))
}

func TestChatDeletionWaitsForTurnAndUploads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := chatFixture(t)
		chat := s.engine.chat.(*taskChat)
		turn, err := chat.reserve("7")
		require.NoError(t, err)
		defer turn.finish()
		first, ok := chat.BeginUpload("7")
		require.True(t, ok)
		second, ok := chat.BeginUpload("7")
		require.True(t, ok)
		require.NotEqual(t, first, second)
		require.True(t, s.BeginDelete("7"))
		_, ok = chat.BeginUpload("7")
		require.False(t, ok)
		done := make(chan error, 1)
		go func() { done <- s.engine.DrainTask(t.Context(), "7", "busy") }()
		<-turn.ctx.Done()
		require.ErrorIs(t, context.Cause(turn.ctx), apperrors.AbortTaskDeleted)
		require.True(t, chat.Busy("7"))
		_, err = chat.reserve("7")
		require.EqualError(t, err, "任务正在删除，无法发送新消息")
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() { chat.FinishUpload(first) })
		}
		wg.Wait()
		chat.FinishUpload("")
		chat.FinishUpload("unknown")
		require.EqualValues(t, 1, s.Runs.InflightCount("7"))
		turn.finish()
		synctest.Wait()
		require.Empty(t, done)
		_, err = chat.reserve("7")
		require.EqualError(t, err, "任务正在删除，无法发送新消息")
		chat.FinishUpload(second)
		require.NoError(t, <-done)
		require.Zero(t, s.Runs.InflightCount("7"))
	})
}

type chatResponder struct {
	ctx         context.Context
	message     string
	id          int64
	seg         int
	respond     func(context.Context, func(db.Activity)) error
	notifyGoals bool
}

func (r *chatResponder) Chat(ctx context.Context, id int64, seg int, _ *agent.Blackboard, _, message string, emit func(db.Activity), notify, resume func(), goal, hint func([]string)) (string, error) {
	r.ctx, r.message, r.id, r.seg = ctx, message, id, seg
	err := r.respond(ctx, emit)
	if r.notifyGoals {
		goal([]string{"added"})
		hint([]string{"hint"})
		notify()
		resume()
	}
	return "", err
}

func useChatAgent(s *scheduler, main taskChatAgent) {
	s.engine.agents.models = &testModels{global: testProvider{prov: &scriptedLLMProvider{}}}
	s.engine.agents.tasks = map[string]*taskAgents{"7": {Main: main}}
}

func TestChatStartsModelOnApplicationLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, task := chatFixture(t)
		chat := s.engine.Chat()
		sessions := mockdb.NewMockMainSessionStore(t)
		s.engine.chat.(*taskChat).sessions = sessions
		writer := mockdb.NewMockExplorationActivityStore(t)
		s.Events.Activities = writer
		info := task.Info()
		wait := make(chan struct{})
		responder := &chatResponder{notifyGoals: true, respond: func(ctx context.Context, emit func(db.Activity)) error {
			<-wait
			emit(db.Activity{Worker: "main", Kind: "text", Summary: "reply"})
			return nil
		}}
		useChatAgent(s, responder)
		var human db.Activity
		mock.InOrder(
			sessions.EXPECT().CurrentMainSeg(int64(70)).Return(3, nil).Once(),
			writer.EXPECT().AppendActivity(info.ExplorationID, mock.Anything).Run(func(_ int64, event db.Activity) {
				require.True(t, chat.Busy("7"))
				human = event
			}).Return(1, nil).Once(),
			writer.EXPECT().AppendActivity(info.ExplorationID, db.Activity{Worker: "main", Kind: "text", Summary: "reply", MainSeg: new(3)}).Return(2, nil).Once(),
		)
		in := dto.ChatInput{Message: "question", Seg: new(-1), Attachments: []dto.ChatAttachment{{Name: "a.txt", Path: "uploads/a.txt", Size: 1}}}
		submission := dto.ChatSubmission{Input: in, AgentMessage: "expanded", Fallback: dto.ChatFallback{Action: dto.ChatAddHint, Text: "unused"}}
		out, err := chat.BeginTurn("7", submission)
		require.NoError(t, err)
		require.Equal(t, dto.ChatResult{Accepted: true, Mode: "llm"}, out)
		require.Equal(t, db.Activity{Worker: "mainagent", Kind: "user", Summary: "question", Detail: human.Detail, MainSeg: new(3)}, human)
		require.JSONEq(t, `{"text":"question","attachments":[{"name":"a.txt","path":"uploads/a.txt","size":1}]}`, human.Detail)
		// The request can release its input as soon as BeginTurn returns.
		in.Attachments[0].Path = "changed"
		*in.Seg = 9
		synctest.Wait()
		require.True(t, chat.Busy("7"))
		require.EqualValues(t, 1, s.engine.ActiveLLMCalls("7"))
		require.NoError(t, responder.ctx.Err())
		_, review, ok := interceptruntime.ReviewEnvironment(responder.ctx)
		require.True(t, ok)
		require.Equal(t, dto.InterceptReviewBackground{Source: dto.InterceptBackgroundUserMessage, Text: "question"}, review)
		require.EqualValues(t, 7, responder.id)
		require.Equal(t, 3, responder.seg)
		require.Contains(t, responder.message, "expanded")
		require.Contains(t, responder.message, filepath.Join(s.engine.agents.dir, "tasks", "7", "uploads/a.txt"))
		_, err = chat.BeginTurn("7", submission)
		require.EqualError(t, err, "主 Agent 正在处理上一条消息，请稍候")
		replacement := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 71})
		s.Runs.Index.Write(func(w taskstate.Writer) { w.Put(replacement) })
		close(wait)
		synctest.Wait()
		require.ErrorIs(t, context.Cause(responder.ctx), apperrors.AbortChatTurnFinished)
		require.False(t, chat.Busy("7"))
		require.Zero(t, s.engine.ActiveLLMCalls("7"))
		require.Len(t, task.DrainTriggers(), 2)
		require.Empty(t, replacement.Wakeups())
	})
}

func TestChatShutdownWaitsForFinalErrorWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, task := chatFixture(t)
		chat := s.engine.Chat()
		s.engine.chat.(*taskChat).sessions = mockdb.NewMockMainSessionStore(t)
		writer := mockdb.NewMockExplorationActivityStore(t)
		s.Events.Activities = writer
		info := task.Info()
		unblock := make(chan struct{})
		writing := make(chan struct{})
		mock.InOrder(
			writer.EXPECT().AppendActivity(info.ExplorationID, db.Activity{Worker: "mainagent", Kind: "user", Summary: "hi", MainSeg: new(0)}).Return(1, nil).Once(),
			writer.EXPECT().AppendActivity(info.ExplorationID, db.Activity{Worker: "mainagent", Kind: "text", Summary: "（主 Agent 出错：failed）", MainSeg: new(0), IsError: true}).
				Run(func(int64, db.Activity) { close(writing); <-unblock }).Return(2, nil).Once(),
		)
		responder := &chatResponder{respond: func(context.Context, func(db.Activity)) error { return errors.New("failed") }}
		useChatAgent(s, responder)
		out, err := chat.BeginTurn("7", dto.ChatSubmission{Input: dto.ChatInput{Message: "hi", Seg: new(0)}, AgentMessage: "hi"})
		require.NoError(t, err)
		require.True(t, out.Accepted)
		<-writing
		require.Zero(t, s.engine.ActiveLLMCalls("7"))
		s.Runs.Users.Cancel(agent.AbortShutdown)
		require.ErrorIs(t, context.Cause(responder.ctx), agent.AbortShutdown)
		joined := make(chan struct{})
		go func() {
			s.Runs.Users.Wait()
			close(joined)
		}()
		synctest.Wait()
		select {
		case <-joined:
			t.Fatal("application released resources before the final write")
		default:
		}
		require.True(t, chat.Busy("7"))
		close(unblock)
		<-joined
		require.False(t, chat.Busy("7"))
	})
}

func TestChatStopSuppressesCancellationErrorUntilModelReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, task := chatFixture(t)
		chat := s.engine.Chat()
		writer := mockdb.NewMockExplorationActivityStore(t)
		s.Events.Activities = writer
		writer.EXPECT().AppendActivity(task.Info().ExplorationID, db.Activity{Worker: "mainagent", Kind: "user", Summary: "hi", MainSeg: new(2)}).Return(1, nil).Once()
		unblock := make(chan struct{})
		responder := &chatResponder{respond: func(ctx context.Context, _ func(db.Activity)) error {
			<-ctx.Done()
			<-unblock
			return errors.New("cancelled")
		}}
		useChatAgent(s, responder)
		input := dto.ChatSubmission{Input: dto.ChatInput{Message: "hi", Seg: new(2)}, AgentMessage: "hi"}
		out, err := chat.BeginTurn("7", input)
		require.NoError(t, err)
		require.True(t, out.Accepted)
		require.True(t, chat.Cancel("7", apperrors.AbortChatStoppedByUser))
		synctest.Wait()
		require.ErrorIs(t, context.Cause(responder.ctx), apperrors.AbortChatStoppedByUser)
		require.True(t, chat.Busy("7"))
		_, err = chat.BeginTurn("7", input)
		require.EqualError(t, err, "主 Agent 正在处理上一条消息，请稍候")
		close(unblock)
		synctest.Wait()
		require.False(t, chat.Busy("7"))
		require.Zero(t, s.engine.ActiveLLMCalls("7"))
	})
}

func TestChatRuleReplyIsSynchronous(t *testing.T) {
	for _, tt := range []struct {
		message string
		command dto.ChatFallback
		reply   string
	}{
		{"意图 x", dto.ChatFallback{Action: dto.ChatAddIntent, Text: "x"}, "已注入一条高优先级意图：x"},
		{"提示 x", dto.ChatFallback{Action: dto.ChatAddHint, Text: "x"}, "已记录提示，规划者下次会读到：x"},
		{"当前进度", dto.ChatFallback{Action: dto.ChatSummary}, `（规则模式，未配置 LLM）当前态势：资产 5，待领意图 2，确认发现 1。
可用指令：以"意图 ..."注入意图，"提示 ..."给规划者提示。`},
	} {
		t.Run(tt.message, func(t *testing.T) {
			s, task := chatFixture(t)
			chat := s.engine.chat.(*taskChat)
			sessions := mockdb.NewMockMainSessionStore(t)
			chat.sessions = sessions
			nodes := mockdb.NewMockExplorationNodeStore(t)
			s.Nodes = nodes
			assets := mockdb.NewMockAssetStore(t)
			chat.assets = assets
			writer := mockdb.NewMockExplorationActivityStore(t)
			s.Events.Activities = writer
			info := task.Info()
			expID := info.ExplorationID
			user := writer.EXPECT().AppendActivity(info.ExplorationID, db.Activity{Worker: "mainagent", Kind: "user", Summary: tt.message, MainSeg: new(4)}).Return(1, nil).Once()
			reply := writer.EXPECT().AppendActivity(info.ExplorationID, db.Activity{Worker: "mainagent", Kind: "text", Summary: tt.reply, MainSeg: new(4)}).Run(func(int64, db.Activity) {
				require.True(t, chat.Busy("7"))
			}).Return(2, nil).Once()
			segment := sessions.EXPECT().CurrentMainSeg(expID).Return(4, nil).Once()
			switch tt.command.Action {
			case dto.ChatAddHint:
				mock.InOrder(segment, user, nodes.EXPECT().AddNode(expID, db.KindHint, map[string]any{"text": "x"}, 0, "active", "human", []int64(nil)).Return(0, errors.New("write failed")).Once(), reply)
			case dto.ChatAddIntent:
				mock.InOrder(segment, user, nodes.EXPECT().AddIntent(expID, map[string]any{"summary": "x"}, 9, []int64(nil), "human").Return(1, nil).Once(), reply)
			case dto.ChatSummary:
				mock.InOrder(segment, user,
					assets.EXPECT().CountsByType().Return(map[string]int{"ip": 2, "domain": 3}, nil).Once(),
					nodes.EXPECT().ListByKind(expID, db.KindFinding, 1000).Return([]*db.Node{{}}, nil).Once(),
					nodes.EXPECT().Frontier(expID, 1000).Return([]*db.Node{{}, {}}, nil).Once(), reply)
			}
			out, err := chat.BeginTurn("7", dto.ChatSubmission{Input: dto.ChatInput{Message: tt.message}, AgentMessage: "expanded", Fallback: tt.command})
			require.NoError(t, err)
			require.Equal(t, dto.ChatResult{Reply: tt.reply, Mode: "rule"}, out)
			require.False(t, chat.Busy("7"))
			s.Runs.Users.Wait()
		})
	}
}

func TestChatReleasesTurnWhenTaskDisappearsBeforeRuleReply(t *testing.T) {
	s, task := chatFixture(t)
	chat := s.engine.Chat()
	writer := mockdb.NewMockExplorationActivityStore(t)
	s.Events.Activities = writer
	writer.EXPECT().AppendActivity(task.Info().ExplorationID, db.Activity{Worker: "mainagent", Kind: "user", Summary: "hi", MainSeg: new(0)}).Run(func(int64, db.Activity) {
		s.Runs.Index.Forget("7", 7)
	}).Return(1, nil).Once()
	out, err := chat.BeginTurn("7", dto.ChatSubmission{Input: dto.ChatInput{Message: "hi"}})
	require.Empty(t, out)
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
	require.EqualError(t, err, "任务正在删除，无法发送新消息")
	require.False(t, chat.Busy("7"))
	s.Runs.Users.Wait()
}
