package conversation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// testExecution keeps application admission and model resolution injectable
// without a server or real model.
type testExecution struct {
	lifecycle.Group
	runner  ChatRunner
	resolve func(dto.Conversation) error
}

func (e *testExecution) Begin(parent context.Context) (context.Context, func(), bool) {
	if e.Group == nil {
		return parent, func() {}, true
	}
	return e.Group.Begin(parent)
}

func (e *testExecution) Runner(c dto.Conversation) (ChatRunner, error) {
	if e.resolve != nil {
		if err := e.resolve(c); err != nil {
			return nil, err
		}
	}
	return e.runner, nil
}

type testRunner struct {
	chat func(context.Context, string, string, string, []dto.ChatAttachment, int, time.Duration, bool, func(Activity)) error
}

func (r testRunner) Chat(ctx context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
	maxTurns int, maxDuration time.Duration, webSearch bool, emit func(Activity)) error {
	if r.chat == nil {
		return nil
	}
	return r.chat(ctx, agentKey, sessionID, message, attachments, maxTurns, maxDuration, webSearch, emit)
}

func TestRunTurnExecutesRetestAndWritesResults(t *testing.T) {
	store := mocks.NewMockConversationStore(t)
	agents := mocks.NewMockAgentStore(t)
	retests := mocks.NewMockFindingRetestStore(t)
	c := dto.Conversation{ID: 7, AgentKey: db.FindingRetestAgentKey}
	retests.EXPECT().FindingRetestForConversation(mock.Anything, c.ID).
		Return(&db.FindingRetest{ID: 11, Status: "pending"}, nil).Once()
	retests.EXPECT().StartFindingRetest(mock.Anything, int64(11)).Return(true, nil).Once()
	retests.EXPECT().FinishFindingRetest(int64(11), "completed", "").Return(nil).Once()
	agents.EXPECT().GetAgentByKey(c.AgentKey).
		Return(&db.Agent{MaxTurns: 2, RunSecs: 30, WebSearch: true}, nil).Once()
	emitted := false
	store.EXPECT().AppendConvActivity(c.ID, mock.MatchedBy(func(a db.Activity) bool {
		return a.Kind == "text" && a.Summary == "step"
	})).Run(func(int64, db.Activity) { emitted = true }).Return(int64(1), nil).Once()
	store.EXPECT().TouchConversation(c.ID).Return(nil).Once()
	runner := testRunner{chat: func(_ context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
		maxTurns int, maxDuration time.Duration, webSearch bool, emit func(Activity)) error {
		require.Equal(t, c.AgentKey, agentKey)
		require.Equal(t, "conv-7", sessionID)
		require.Equal(t, "do it", message)
		require.Empty(t, attachments)
		require.Equal(t, 2, maxTurns)
		require.Equal(t, 30*time.Second, maxDuration)
		require.True(t, webSearch)
		emit(Activity{Kind: "text", Summary: "step"})
		return nil
	}}
	s := &binding{agents: agents, store: store, retests: retests, State: &State{}, execution: &testExecution{runner: runner}, ctx: t.Context()}
	s.runTurn(c, dto.ConversationTurn{Message: "do it"})
	require.True(t, emitted)
	require.True(t, s.idle(), "a synchronous turn releases its busy marker")
}

func TestRetestTurnSealsFailedWhenModelUnavailable(t *testing.T) {
	store := mocks.NewMockConversationStore(t)
	retests := mocks.NewMockFindingRetestStore(t)
	c := dto.Conversation{ID: 7, AgentKey: db.FindingRetestAgentKey}
	retests.EXPECT().FindingRetestForConversation(mock.Anything, c.ID).
		Return(&db.FindingRetest{ID: 11, Status: "pending"}, nil).Once()
	retests.EXPECT().StartFindingRetest(mock.Anything, int64(11)).Return(true, nil).Once()
	retests.EXPECT().FinishFindingRetest(int64(11), "failed", "no model").Return(nil).Once()
	s := &binding{store: store, retests: retests, State: &State{}, execution: &testExecution{
		resolve: func(dto.Conversation) error { return errors.New("no model") },
	}, ctx: t.Context()}
	s.runTurn(c, dto.ConversationTurn{Message: "do it"})
	require.True(t, s.idle())
}

func TestStartUserOwnsTurnThroughFinalWrite(t *testing.T) {
	users := lifecycle.New()
	store := mocks.NewMockConversationStore(t)
	agents := mocks.NewMockAgentStore(t)
	profile := int64(8)
	c := dto.Conversation{ID: 7, AgentKey: "custom", LLMProfileID: &profile}
	in := dto.ConversationTurn{Message: "expanded", Attachments: []dto.ChatAttachment{{Name: "first"}}}
	agents.EXPECT().GetAgentByKey(c.AgentKey).Return(&db.Agent{MaxTurns: 3, RunSecs: 9, WebSearch: true}, nil).Once()
	store.EXPECT().TouchConversation(c.ID).Return(nil).Once()
	proceed := make(chan struct{})
	runner := testRunner{chat: func(ctx context.Context, key, session, message string, attachments []dto.ChatAttachment, turns int, duration time.Duration, web bool, _ func(Activity)) error {
		if ctx.Err() != nil || key != c.AgentKey || session != "conv-7" || message != "expanded" || attachments[0].Name != "first" || turns != 3 || duration != 9*time.Second || !web {
			t.Error("unexpected context or execution parameters")
		}
		return nil
	}}
	checks := 0
	execution := &testExecution{Group: users, runner: runner, resolve: func(got dto.Conversation) error {
		checks++
		if checks == 2 {
			<-proceed
		}
		if *got.LLMProfileID != 8 {
			t.Error("profile changed after admission")
		}
		return nil
	}}
	s := &binding{State: &State{}, ctx: t.Context(), execution: execution, store: store, agents: agents}
	reserved, err := s.Reserve(c)
	require.NoError(t, err)
	require.True(t, reserved)
	s.StartUser(c, in, "original")
	profile = 100
	in.Attachments[0].Name = "changed"
	require.True(t, s.Running([]int64{7})[7])
	close(proceed)
	users.Wait()
	require.Equal(t, 2, checks)
	require.True(t, s.idle())
}

func TestRunNewPersistsOnceAndWaitsForFinalWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := mocks.NewMockConversationStore(t)
		agents := mocks.NewMockAgentStore(t)
		row := &db.Conversation{ID: 7, AgentKey: "custom", Title: strings.Repeat("会", 60) + "…"}
		message := "首行\r\n第二行"
		finalWrite := make(chan struct{})
		mock.InOrder(
			store.EXPECT().CreateConversation(row.AgentKey, row.Title, (*int64)(nil)).Return(row, nil).Once(),
			store.EXPECT().AppendConvActivity(row.ID, db.Activity{
				Worker: row.AgentKey, Kind: "user", Summary: "首行", Detail: message,
			}).Return(int64(0), errors.New("best-effort write failed")).Once(),
			agents.EXPECT().GetAgentByKey(row.AgentKey).Return(&db.Agent{}, nil).Once(),
			store.EXPECT().TouchConversation(row.ID).Run(func(int64) { <-finalWrite }).Return(nil).Once(),
		)
		called := make(chan string, 1)
		runner := testRunner{chat: func(_ context.Context, _, _, text string, _ []dto.ChatAttachment, _ int, _ time.Duration, _ bool, _ func(Activity)) error {
			called <- text
			return nil
		}}
		s := &binding{State: &State{}, ctx: t.Context(), store: store, agents: agents, execution: &testExecution{runner: runner}}
		done := make(chan error, 1)
		go func() { done <- s.RunNew(row.AgentKey, strings.Repeat("会", 61), message) }()
		synctest.Wait()
		require.Len(t, called, 1)
		require.Equal(t, message, <-called)
		require.True(t, s.Running([]int64{row.ID})[row.ID])
		require.Empty(t, done)
		close(finalWrite)
		require.NoError(t, <-done)
		require.True(t, s.idle())
	})
}

func TestRunNewStopsOnCreationFailure(t *testing.T) {
	store := mocks.NewMockConversationStore(t)
	failure := errors.New("create failed")
	store.EXPECT().CreateConversation("custom", "title", (*int64)(nil)).Return(nil, failure).Once()
	s := &binding{State: &State{}, store: store}
	require.ErrorIs(t, s.RunNew("custom", "title", "message"), failure)
	require.True(t, s.idle())
}
