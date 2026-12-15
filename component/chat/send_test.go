package chat

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

var errTest = errors.New("main agent failed")

const (
	defaultTimeout = time.Second
	tickInterval   = 5 * time.Millisecond
)

type composeFunc func(context.Context, string) (string, error)

func (f composeFunc) Compose(ctx context.Context, message string) (string, error) {
	return f(ctx, message)
}

func (composeFunc) Search(context.Context, dto.ChatMentionSearch) (dto.ChatMentionPage, error) {
	panic("unexpected search")
}

type fakeSender struct {
	run func(context.Context, int, string, []dto.ChatAttachment) error
}

func (f fakeSender) Run(ctx context.Context, seg int, message string, attachments []dto.ChatAttachment) error {
	return f.run(ctx, seg, message, attachments)
}

type fakeExecution struct {
	mu         sync.Mutex
	activities []chatruntime.Activity
	sender     chatruntime.Sender
	segment    int
	begin      func() (context.Context, func(), bool)
}

func (e *fakeExecution) BeginTurn() (context.Context, func(), bool) {
	if e.begin != nil {
		return e.begin()
	}
	return context.Background(), func() {}, true
}

func (e *fakeExecution) MainSegment(string) int { return e.segment }

func (e *fakeExecution) EmitActivity(_ string, activity chatruntime.Activity) {
	e.mu.Lock()
	e.activities = append(e.activities, activity)
	e.mu.Unlock()
}

func (e *fakeExecution) MainAgent(string) (chatruntime.Sender, bool) {
	if e.sender == nil {
		return nil, false
	}
	return e.sender, true
}

func (e *fakeExecution) emitted() []chatruntime.Activity {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]chatruntime.Activity(nil), e.activities...)
}

func sendService(reader *mockruntime.MockTaskReader, execution *fakeExecution) *service {
	return &service{
		tasks:     reader,
		state:     &chatruntime.State{},
		execution: execution,
		mentions:  composeFunc(func(_ context.Context, message string) (string, error) { return message, nil }),
	}
}

func TestSendPreservesAdmissionErrors(t *testing.T) {
	t.Run("missing task", func(t *testing.T) {
		reader := mockruntime.NewMockTaskReader(t)
		reader.EXPECT().Get("7").Return(nil).Once()
		_, err := sendService(reader, &fakeExecution{}).Send(t.Context(), "7", dto.ChatInput{Message: "hi"})
		require.EqualError(t, err, "任务正在删除，无法发送新消息")
	})
	t.Run("deleting task", func(t *testing.T) {
		reader := mockruntime.NewMockTaskReader(t)
		reader.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
		reader.EXPECT().IsDeleting("7").Return(true).Once()
		_, err := sendService(reader, &fakeExecution{}).Send(t.Context(), "7", dto.ChatInput{Message: "hi"})
		require.EqualError(t, err, "任务正在删除，无法发送新消息")
	})
	t.Run("busy task", func(t *testing.T) {
		reader := mockruntime.NewMockTaskReader(t)
		reader.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
		reader.EXPECT().IsDeleting("7").Return(false).Once()
		s := sendService(reader, &fakeExecution{})
		require.NoError(t, s.state.WithLock(func(turns *chatruntime.Locked) error {
			turns.Start("7", func(error) {})
			return nil
		}))
		_, err := s.Send(t.Context(), "7", dto.ChatInput{Message: "hi"})
		require.EqualError(t, err, "主 Agent 正在处理上一条消息，请稍候")
	})
	t.Run("server stopping", func(t *testing.T) {
		reader := mockruntime.NewMockTaskReader(t)
		reader.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
		reader.EXPECT().IsDeleting("7").Return(false).Once()
		s := sendService(reader, &fakeExecution{begin: func() (context.Context, func(), bool) {
			return nil, nil, false
		}})
		_, err := s.Send(t.Context(), "7", dto.ChatInput{Message: "hi"})
		require.EqualError(t, err, "server is stopping")
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Unavailable, app.Kind)
	})
}

func TestSendRunsMainAgentDetached(t *testing.T) {
	reader := mockruntime.NewMockTaskReader(t)
	reader.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
	reader.EXPECT().IsDeleting("7").Return(false).Once()
	ran := make(chan struct{})
	var gotSeg int
	var gotMessage string
	var gotAttachments []dto.ChatAttachment
	execution := &fakeExecution{
		segment: 4,
		sender: fakeSender{run: func(_ context.Context, seg int, message string, attachments []dto.ChatAttachment) error {
			gotSeg, gotMessage, gotAttachments = seg, message, attachments
			close(ran)
			return nil
		}},
	}
	s := sendService(reader, execution)
	attachments := []dto.ChatAttachment{{Name: "a.txt", Path: "uploads/a.txt", Size: 3}}
	out, err := s.Send(t.Context(), "7", dto.ChatInput{Message: "hi", Attachments: attachments})
	require.NoError(t, err)
	require.Equal(t, dto.ChatResult{Accepted: true, Mode: "llm"}, out)
	<-ran
	require.Equal(t, 4, gotSeg)
	require.Equal(t, "hi", gotMessage)
	require.Equal(t, attachments, gotAttachments)
	require.Eventually(t, func() bool { return !s.state.Busy("7") }, defaultTimeout, tickInterval)
	require.Len(t, execution.emitted(), 1)
	human := execution.emitted()[0]
	require.Equal(t, chatruntime.Activity{Worker: "mainagent", Kind: "user", Summary: "hi", Detail: human.Detail, MainSeg: 4}, human)
	require.Contains(t, human.Detail, `"attachments"`)
}

func TestSendReportsMainAgentFailure(t *testing.T) {
	reader := mockruntime.NewMockTaskReader(t)
	reader.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
	reader.EXPECT().IsDeleting("7").Return(false).Once()
	execution := &fakeExecution{sender: fakeSender{run: func(context.Context, int, string, []dto.ChatAttachment) error {
		return errTest
	}}}
	s := sendService(reader, execution)
	out, err := s.Send(t.Context(), "7", dto.ChatInput{Message: "hi"})
	require.NoError(t, err)
	require.True(t, out.Accepted)
	require.Eventually(t, func() bool {
		activities := execution.emitted()
		return len(activities) == 2 && activities[1].IsError
	}, defaultTimeout, tickInterval)
}

func TestSendUsesFallbackWithoutMainAgent(t *testing.T) {
	reader := mockruntime.NewMockTaskReader(t)
	reader.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7", ExplorationID: 11}}).Once()
	reader.EXPECT().IsDeleting("7").Return(false).Once()
	execution := &fakeExecution{segment: 2}
	s := sendService(reader, execution)
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().ExplorationID("7").Return(12, true).Once()
	s.registry = registry
	nodes := mockdb.NewMockExplorationNodeStore(t)
	nodes.EXPECT().AddNode(int64(12), db.KindHint, map[string]any{"text": "x"}, 0, "active", "human", []int64(nil)).Return(1, nil).Once()
	s.nodes = nodes
	s.mentions = composeFunc(func(context.Context, string) (string, error) { return "expanded message", nil })
	out, err := s.Send(t.Context(), "7", dto.ChatInput{Message: "提示 x"})
	require.NoError(t, err)
	const reply = "已记录提示，规划者下次会读到：x"
	require.Equal(t, dto.ChatResult{Reply: reply, Mode: "rule"}, out)
	require.Equal(t, []chatruntime.Activity{
		{Worker: "mainagent", Kind: "user", Summary: "提示 x", MainSeg: 2},
		{Worker: "mainagent", Kind: "text", Summary: reply, MainSeg: 2},
	}, execution.emitted())
	require.False(t, s.state.Busy("7"))
}

func TestSendReleasesTurnWhenTaskDisappearsBeforeFallback(t *testing.T) {
	reader := mockruntime.NewMockTaskReader(t)
	reader.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
	reader.EXPECT().IsDeleting("7").Return(false).Once()
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().ExplorationID("7").Return(0, false).Once()
	released := 0
	execution := &fakeExecution{begin: func() (context.Context, func(), bool) {
		return t.Context(), func() { released++ }, true
	}}
	s := sendService(reader, execution)
	s.registry = registry
	out, err := s.Send(t.Context(), "7", dto.ChatInput{Message: "意图 x"})
	require.Equal(t, dto.ChatResult{}, out)
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Conflict, app.Kind)
	require.EqualError(t, err, "任务正在删除，无法发送新消息")
	require.Equal(t, []chatruntime.Activity{{Worker: "mainagent", Kind: "user", Summary: "意图 x"}}, execution.emitted())
	require.False(t, s.state.Busy("7"))
	require.Equal(t, 1, released)
}
