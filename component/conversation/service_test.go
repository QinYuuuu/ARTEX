package conversation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// testExecution keeps application admission and model resolution injectable
// without a server or real model.
type testExecution struct {
	users   *lifecycle.Group
	runner  convruntime.ChatRunner
	resolve func(dto.Conversation) error
}

func (e *testExecution) Begin(parent context.Context) (context.Context, func(), bool) {
	if e.users == nil {
		return parent, func() {}, true
	}
	return e.users.Begin(parent)
}

func (e *testExecution) Runner(c dto.Conversation) (convruntime.ChatRunner, error) {
	if e.resolve != nil {
		if err := e.resolve(c); err != nil {
			return nil, err
		}
	}
	return e.runner, nil
}

type testRunner struct {
	chat func(context.Context, string, string, string, []dto.ChatAttachment, int, time.Duration, bool, func(convruntime.Activity)) error
}

func (r testRunner) Chat(ctx context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
	maxTurns int, maxDuration time.Duration, webSearch bool, emit func(convruntime.Activity)) error {
	if r.chat == nil {
		return nil
	}
	return r.chat(ctx, agentKey, sessionID, message, attachments, maxTurns, maxDuration, webSearch, emit)
}

func TestCreateValidationAndDefaults(t *testing.T) {
	profileID := int64(9)
	for _, tt := range []struct {
		name, key, title string
		profile          *int64
		agent            bool
		want             string
	}{
		{name: "empty key", key: " ", want: "agent_key 不能为空"},
		{name: "long key", key: strings.Repeat("会", 121), want: "agent_key 最多 120 个字符"},
		{name: "unknown agent before profile", key: "missing", profile: &profileID, want: "agent 不存在"},
		{name: "bad profile before title", key: "auto", agent: true, profile: &profileID, title: strings.Repeat("会", 201), want: "指定的 LLM 配置不存在或未设置 API Key"},
		{name: "long title", key: "auto", agent: true, title: strings.Repeat("会", 201), want: "标题最多 200 个字符"},
		{name: "default", key: " auto ", agent: true, title: " \n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := mocks.NewMockConversationStore(t)
			agents := mocks.NewMockAgentStore(t)
			profiles := mocks.NewMockLLMStore(t)
			s := &service{agents: agents, store: m, profiles: profiles}
			if tt.key == "missing" {
				agents.On("GetAgentByKey", "missing").Return(nil, nil).Once()
			} else if tt.agent {
				agents.On("GetAgentByKey", "auto").Return(&db.Agent{}, nil).Once()
				if tt.profile != nil {
					profiles.EXPECT().ProfileByID(*tt.profile).Return(nil, nil).Once()
				}
			}
			if tt.want == "" {
				m.On("CreateConversation", "auto", "新对话", (*int64)(nil)).Return(&db.Conversation{ID: 5, Title: "新对话"}, nil).Once()
			}
			c, err := s.Create(t.Context(), dto.ConversationCreate{AgentKey: tt.key, Title: tt.title, LLMProfileID: tt.profile})
			if tt.want != "" {
				require.EqualError(t, err, tt.want)
			} else {
				require.NoError(t, err)
				require.Equal(t, int64(5), c.ID)
			}
		})
	}
}

func TestConversationProfileBinding(t *testing.T) {
	store := mocks.NewMockConversationStore(t)
	agents := mocks.NewMockAgentStore(t)
	profiles := mocks.NewMockLLMStore(t)
	s := &service{agents: agents, store: store, profiles: profiles}
	first, next := int64(9), int64(11)
	row := &db.Conversation{ID: 7, AgentKey: "auto", Title: "新对话", LLMProfileID: &first}
	mock.InOrder(
		agents.EXPECT().GetAgentByKey("auto").Return(&db.Agent{}, nil).Once(),
		profiles.EXPECT().ProfileByID(first).Return(&db.LLMProfile{APIKey: " key "}, nil).Once(),
		store.EXPECT().CreateConversation("auto", "新对话", &first).Return(row, nil).Once(),
		profiles.EXPECT().ProfileByID(next).Return(&db.LLMProfile{APIKey: "key"}, nil).Once(),
		store.EXPECT().UpdateConversationProfile(row.ID, &next).Return(nil).Once(),
		store.EXPECT().UpdateConversationProfile(row.ID, (*int64)(nil)).Return(nil).Once(),
	)
	c, err := s.Create(t.Context(), dto.ConversationCreate{AgentKey: "auto", LLMProfileID: &first})
	require.NoError(t, err)
	require.Equal(t, &first, c.LLMProfileID)
	require.NoError(t, s.UpdateProfile(t.Context(), c, &next))
	require.NoError(t, s.UpdateProfile(t.Context(), c, nil))
}

func TestUpdateProfileRejectsUnusableProfileBeforeWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile *db.LLMProfile
		err     error
	}{
		{"missing", nil, nil},
		{"blank key", &db.LLMProfile{APIKey: " \t\n "}, nil},
		{"read failure", nil, errors.New("read failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profiles := mocks.NewMockLLMStore(t)
			s := &service{store: mocks.NewMockConversationStore(t), profiles: profiles}
			id := int64(9)
			profiles.EXPECT().ProfileByID(id).Return(tc.profile, tc.err).Once()
			err := s.UpdateProfile(t.Context(), dto.Conversation{ID: 7}, &id)
			require.Equal(t, apperrors.New(apperrors.Invalid, "指定的 LLM 配置不存在或未设置 API Key"), err)
		})
	}
}

func TestRenameAndPin(t *testing.T) {
	m := mocks.NewMockConversationStore(t)
	s := &service{store: m}
	c := dto.Conversation{ID: 7}
	_, err := s.Rename(t.Context(), c, dto.ConversationPatch{})
	require.EqualError(t, err, "至少需要提供 title 或 pinned")
	blank := " \n"
	_, err = s.Rename(t.Context(), c, dto.ConversationPatch{Title: &blank})
	require.EqualError(t, err, "标题不能为空")
	long := strings.Repeat("会", 201)
	_, err = s.Rename(t.Context(), c, dto.ConversationPatch{Title: &long})
	require.EqualError(t, err, "标题最多 200 个字符")
	title, pinned := " renamed ", false
	normalized := "renamed"
	m.On("UpdateConversation", int64(7), db.ConversationPatch{Title: &normalized, Pinned: &pinned}).Return(&db.Conversation{ID: 7, Title: normalized}, nil).Once()
	got, err := s.Rename(t.Context(), c, dto.ConversationPatch{Title: &title, Pinned: &pinned})
	require.NoError(t, err)
	require.Equal(t, normalized, got.Title)
}
func TestDeleteBatchValidationOrderAndMissing(t *testing.T) {
	m := mocks.NewMockConversationStore(t)
	var events []string
	turns := &convruntime.State{}
	for _, id := range []int64{7, 8, 9} {
		turns.SetCancel(id, func(error) { events = append(events, "cancel") })
	}
	s := &service{store: m, turns: turns}
	for _, ids := range [][]int64{nil, {0}, {-1}} {
		_, err := s.DeleteBatch(t.Context(), ids)
		require.Error(t, err)
	}
	many := make([]int64, 101)
	for i := range many {
		many[i] = int64(i + 1)
	}
	_, err := s.DeleteBatch(t.Context(), many)
	require.Error(t, err)
	require.Empty(t, events)
	m.On("DeleteConversations", []int64{7, 8}).Run(func(mock.Arguments) { require.Equal(t, []string{"cancel", "cancel"}, events) }).Return([]int64{7}, nil).Once()
	got, err := s.DeleteBatch(t.Context(), []int64{7, 8, 7})
	require.NoError(t, err)
	require.Equal(t, []dto.ConversationDeleteItem{{ID: 7, OK: true}, {ID: 8, Error: "conversation not found"}}, got)
	m.On("DeleteConversation", int64(9)).Run(func(mock.Arguments) { require.Len(t, events, 3) }).Return(errors.New("delete failed")).Once()
	require.EqualError(t, s.Delete(t.Context(), dto.Conversation{ID: 9}), "delete failed")
}
func TestDeleteCancelsOnlySelectedSideRequestsBeforePersistence(t *testing.T) {
	for _, batch := range []bool{false, true} {
		for _, fail := range []bool{false, true} {
			name := "single"
			if batch {
				name = "batch"
			}
			if fail {
				name += " storage failure"
			}
			t.Run(name, func(t *testing.T) {
				state := newSideRuns(t)
				first := startSideRun(t, state, "first", dto.SideQuestionParent{ConversationID: 7})
				second := startSideRun(t, state, "second", dto.SideQuestionParent{ConversationID: 8})
				other := startSideRun(t, state, "other", dto.SideQuestionParent{ConversationID: 9})
				task := startSideRun(t, state, "task", dto.SideQuestionParent{TaskID: 7})
				var canceled []int64
				store := mocks.NewMockConversationStore(t)
				turns := &convruntime.State{}
				for _, id := range []int64{7, 8} {
					turns.SetCancel(id, func(cause error) {
						require.ErrorIs(t, cause, apperrors.AbortChatStoppedByUser)
						canceled = append(canceled, id)
						if id == 7 {
							require.NoError(t, first.Err(), "cancel conversation before its side requests")
						} else {
							require.ErrorIs(t, first.Err(), context.Canceled)
							require.NoError(t, second.Err())
						}
					})
				}
				s := &service{store: store, sideRuns: state, turns: turns}
				if batch {
					_, err := s.DeleteBatch(t.Context(), []int64{7, 0})
					require.Error(t, err)
					require.Empty(t, canceled)
					require.NoError(t, first.Err(), "validate the entire batch before cancellation")
				}
				check := func() {
					require.ErrorIs(t, first.Err(), context.Canceled)
					if batch {
						require.Equal(t, []int64{7, 8}, canceled)
						require.ErrorIs(t, second.Err(), context.Canceled)
					} else {
						require.Equal(t, []int64{7}, canceled)
						require.NoError(t, second.Err())
					}
					require.NoError(t, other.Err())
					require.NoError(t, task.Err())
				}
				var storageErr, err error
				if fail {
					storageErr = errors.New("delete failed")
				}
				if batch {
					store.EXPECT().DeleteConversations([]int64{7, 8}).Run(func([]int64) { check() }).Return([]int64{7}, storageErr).Once()
					_, err = s.DeleteBatch(t.Context(), []int64{7, 8, 7})
				} else {
					store.EXPECT().DeleteConversation(int64(7)).Run(func(int64) { check() }).Return(storageErr).Once()
					err = s.Delete(t.Context(), dto.Conversation{ID: 7})
				}
				require.ErrorIs(t, err, storageErr)
				require.ErrorIs(t, first.Err(), context.Canceled, "storage failure must not undo cancellation")
			})
		}
	}
}

func TestStopKeepsConversationBusyUntilRunnerFinishes(t *testing.T) {
	turns := &convruntime.State{}
	s := &service{turns: turns}
	c := dto.Conversation{ID: 7}
	status, err := s.Stop(t.Context(), c)
	require.NoError(t, err)
	require.Equal(t, "idle", status)
	require.True(t, turns.Acquire(c.ID))
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	turns.SetCancel(c.ID, cancel)
	status, err = s.Stop(t.Context(), c)
	require.NoError(t, err)
	require.Equal(t, "stopping", status)
	require.ErrorIs(t, context.Cause(ctx), apperrors.AbortChatStoppedByUser)
	require.True(t, turns.Running([]int64{c.ID})[c.ID])
	require.False(t, turns.Acquire(c.ID))
	turns.Finish(c.ID, cancel, apperrors.AbortChatTurnFinished)
	status, err = s.Stop(t.Context(), c)
	require.NoError(t, err)
	require.Equal(t, "idle", status)
}

func TestDeletingIdleConversationStillCancelsSideRequests(t *testing.T) {
	state := newSideRuns(t)
	ctx := startSideRun(t, state, "request", dto.SideQuestionParent{ConversationID: 7})
	store := mocks.NewMockConversationStore(t)
	s := &service{store: store, turns: &convruntime.State{}, sideRuns: state}
	store.EXPECT().DeleteConversation(int64(7)).Run(func(int64) {
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	}).Return(nil).Once()
	require.NoError(t, s.Delete(t.Context(), dto.Conversation{ID: 7}))
}

func TestMessagesPaginationAndValues(t *testing.T) {
	m := mocks.NewMockConversationStore(t)
	c := dto.Conversation{ID: 7}
	s := &service{store: m, turns: &convruntime.State{}}
	s.turns.MarkBusy(7)
	since := int64(12)
	now := time.Date(2026, 1, 2, 3, 4, 5, 123, time.UTC)
	zero := 0
	m.On("ConvActivityList", int64(7), int64(12), 1000).Return([]db.Activity{{ID: 13, Kind: "result", CreatedAt: now, InputTokens: &zero}}, int64(13), nil).Once()
	out, err := s.Messages(t.Context(), c, dto.ConversationMessageQuery{Since: &since, Before: 99, Limit: 2})
	require.NoError(t, err)
	require.Equal(t, int64(13), out.Cursor)
	require.True(t, out.Running)
	require.False(t, out.HasMore)
	require.Equal(t, "2026-01-02T03:04:05Z", out.Items[0].TS)
	require.Equal(t, &zero, out.Items[0].InputTokens)
	m.On("ConvActivityPage", int64(7), int64(22), 3).Return([]db.Activity{{ID: 17}, {ID: 19}}, true, nil).Once()
	out, err = s.Messages(t.Context(), c, dto.ConversationMessageQuery{Before: 22, Limit: 3})
	require.NoError(t, err)
	require.Equal(t, int64(19), out.Cursor)
	require.True(t, out.HasMore)
	m.On("ConvActivityPage", int64(7), int64(17), 3).Return([]db.Activity{}, false, nil).Once()
	out, err = s.Messages(t.Context(), c, dto.ConversationMessageQuery{Before: 17, Limit: 3})
	require.NoError(t, err)
	require.Equal(t, int64(17), out.Cursor)
	require.NotNil(t, out.Items)
	require.Empty(t, out.Items)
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
		maxTurns int, maxDuration time.Duration, webSearch bool, emit func(convruntime.Activity)) error {
		require.Equal(t, c.AgentKey, agentKey)
		require.Equal(t, "conv-7", sessionID)
		require.Equal(t, "do it", message)
		require.Empty(t, attachments)
		require.Equal(t, 2, maxTurns)
		require.Equal(t, 30*time.Second, maxDuration)
		require.True(t, webSearch)
		emit(convruntime.Activity{Kind: "text", Summary: "step"})
		return nil
	}}
	s := &service{agents: agents, store: store, retests: retests, turns: &convruntime.State{}, execution: &testExecution{runner: runner}, ctx: t.Context()}
	s.RunTurn(c, dto.ConversationTurn{Message: "do it"})
	require.True(t, emitted)
	require.True(t, s.turns.Idle(), "a synchronous turn releases its busy marker")
}

func TestRetestTurnSealsFailedWhenModelUnavailable(t *testing.T) {
	store := mocks.NewMockConversationStore(t)
	retests := mocks.NewMockFindingRetestStore(t)
	c := dto.Conversation{ID: 7, AgentKey: db.FindingRetestAgentKey}
	retests.EXPECT().FindingRetestForConversation(mock.Anything, c.ID).
		Return(&db.FindingRetest{ID: 11, Status: "pending"}, nil).Once()
	retests.EXPECT().StartFindingRetest(mock.Anything, int64(11)).Return(true, nil).Once()
	retests.EXPECT().FinishFindingRetest(int64(11), "failed", "no model").Return(nil).Once()
	s := &service{store: store, retests: retests, turns: &convruntime.State{}, execution: &testExecution{
		resolve: func(dto.Conversation) error { return errors.New("no model") },
	}, ctx: t.Context()}
	s.RunTurn(c, dto.ConversationTurn{Message: "do it"})
	require.True(t, s.turns.Idle())
}

func TestRunNewCreatesRecordsAndRunsSynchronously(t *testing.T) {
	store := mocks.NewMockConversationStore(t)
	agents := mocks.NewMockAgentStore(t)
	row := &db.Conversation{ID: 7, AgentKey: "custom", Title: "title"}
	title := strings.Repeat("会", 61)
	store.EXPECT().CreateConversation("custom", strings.Repeat("会", 60)+"…", (*int64)(nil)).Return(row, nil).Once()
	store.EXPECT().AppendConvActivity(int64(7), mock.MatchedBy(func(a db.Activity) bool {
		return a.Worker == "custom" && a.Kind == "user" && a.Summary == "body" && a.Detail == "body"
	})).Return(int64(1), nil).Once()
	agents.EXPECT().GetAgentByKey("custom").Return(&db.Agent{MaxTurns: 1, RunSecs: 2}, nil).Once()
	store.EXPECT().TouchConversation(int64(7)).Return(nil).Once()

	started := false
	users := &lifecycle.Group{}
	runner := testRunner{chat: func(_ context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
		maxTurns int, maxDuration time.Duration, webSearch bool, _ func(convruntime.Activity)) error {
		require.Equal(t, "custom", agentKey)
		require.Equal(t, "conv-7", sessionID)
		require.Equal(t, "body", message)
		require.Empty(t, attachments)
		require.Equal(t, 1, maxTurns)
		require.Equal(t, 2*time.Second, maxDuration)
		require.False(t, webSearch)
		started = true
		return nil
	}}
	s := &service{agents: agents, store: store, turns: &convruntime.State{}, execution: &testExecution{users: users, runner: runner}, ctx: t.Context()}
	require.NoError(t, s.RunNew("custom", title, "body"))
	require.True(t, started)
	require.True(t, s.turns.Idle(), "RunNew waits for the turn and its cleanup")
	users.Wait()
}

func TestSendPersistsBeforeStartAndKeepsBestEffortWrites(t *testing.T) {
	m := mocks.NewMockConversationStore(t)
	agents := mocks.NewMockAgentStore(t)
	mentions := mockcomponent.NewMockChatMentions(t)
	var events []string
	c := dto.Conversation{ID: 7, AgentKey: "auto", Title: "新对话"}
	atts := []dto.ChatAttachment{{Name: "x", Path: "uploads/x", Size: 1}}
	request, cancel := context.WithCancel(t.Context())
	cancel()
	mentions.EXPECT().Compose(t.Context(), "hello\nworld").Run(func(ctx context.Context, _ string) {
		require.NoError(t, ctx.Err(), "reference preparation must retain the application context")
		events = append(events, "mentions")
	}).Return("expanded", nil).Once()
	users := &lifecycle.Group{}
	runner := testRunner{chat: func(ctx context.Context, agentKey, sessionID, message string, attachments []dto.ChatAttachment,
		maxTurns int, maxDuration time.Duration, webSearch bool, _ func(convruntime.Activity)) error {
		// The detached turn keeps the application context, not the request's.
		require.NoError(t, ctx.Err())
		require.Equal(t, "auto", agentKey)
		require.Equal(t, "conv-7", sessionID)
		require.Equal(t, "expanded", message)
		require.Equal(t, atts, attachments)
		require.Equal(t, 3, maxTurns)
		require.Equal(t, 9*time.Second, maxDuration)
		require.True(t, webSearch)
		events = append(events, "run")
		return nil
	}}
	s := &service{agents: agents, store: m, mentions: mentions, ctx: t.Context(), turns: &convruntime.State{}, execution: &testExecution{
		users:  users,
		runner: runner,
		resolve: func(got dto.Conversation) error {
			require.Equal(t, c, got)
			events = append(events, "model")
			return nil
		},
	}}
	m.On("AppendConvActivity", int64(7), mock.MatchedBy(func(a db.Activity) bool {
		require.Equal(t, "hello", a.Summary)
		require.Equal(t, "user", a.Kind)
		require.Equal(t, "auto", a.Worker)
		require.JSONEq(t, `{"text":"hello\nworld","attachments":[{"name":"x","path":"uploads/x","size":1}]}`, a.Detail)
		return true
	})).Run(func(mock.Arguments) {
		require.True(t, s.turns.Running([]int64{c.ID})[c.ID])
		events = append(events, "append")
	}).Return(int64(0), errors.New("write failed")).Once()
	m.On("RenameConversation", int64(7), "hello").Run(func(mock.Arguments) { events = append(events, "title") }).Return(errors.New("write failed")).Once()
	m.On("TouchConversation", int64(7)).Run(func(mock.Arguments) { events = append(events, "touch") }).Return(nil)
	agents.On("GetAgentByKey", "auto").Return(&db.Agent{MaxTurns: 3, RunSecs: 9, WebSearch: true}, nil).Once()
	require.NoError(t, s.Send(request, c, dto.ChatInput{Message: " hello\nworld ", Attachments: atts}))
	users.Wait()
	require.Equal(t, []string{"mentions", "model", "append", "title", "touch", "model", "run", "touch"}, events)
}
func TestRejectedSendHasNoWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		want   error
		events []string
	}{
		{"empty", apperrors.New(apperrors.Invalid, "消息不能为空"), nil},
		{"mention", apperrors.New(apperrors.Invalid, "bad mention"), []string{"mentions"}},
		{"model", apperrors.New(apperrors.Unavailable, "model unavailable"), []string{"mentions", "model"}},
		{"busy", apperrors.New(apperrors.Conflict, "该会话正在处理上一条消息，请稍候"), []string{"mentions", "model"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mocks.NewMockConversationStore(t)
			mentions := mockcomponent.NewMockChatMentions(t)
			var events []string
			if tc.name != "empty" {
				var composeErr error
				if tc.name == "mention" {
					composeErr = tc.want
				}
				mentions.EXPECT().Compose(t.Context(), "hello").Run(func(context.Context, string) {
					events = append(events, "mentions")
				}).Return("expanded", composeErr).Once()
			}
			s := &service{store: m, mentions: mentions, ctx: t.Context(), turns: &convruntime.State{}, execution: &testExecution{
				resolve: func(dto.Conversation) error {
					events = append(events, "model")
					if tc.name == "model" {
						return tc.want
					}
					return nil
				},
			}}
			if tc.name == "busy" {
				s.turns.MarkBusy(7)
			}
			msg := "hello"
			if tc.name == "empty" {
				msg = " "
			}
			err := s.Send(t.Context(), dto.Conversation{ID: 7}, dto.ChatInput{Message: msg})
			require.Equal(t, tc.want, err)
			require.Equal(t, tc.events, events)
			require.Equal(t, tc.name == "busy", s.turns.Running([]int64{7})[7])
		})
	}
}

func TestSendAttachmentsOnly(t *testing.T) {
	store := mocks.NewMockConversationStore(t)
	agents := mocks.NewMockAgentStore(t)
	mentions := mockcomponent.NewMockChatMentions(t)
	c := dto.Conversation{ID: 7, AgentKey: "auto", Title: "新对话"}
	atts := []dto.ChatAttachment{{Name: "x", Path: "uploads/x", Size: 1}}
	mentions.EXPECT().Compose(t.Context(), "").Return("", nil).Once()
	started := false
	users := &lifecycle.Group{}
	runner := testRunner{chat: func(_ context.Context, _, sessionID, message string, attachments []dto.ChatAttachment,
		_ int, _ time.Duration, _ bool, _ func(convruntime.Activity)) error {
		require.Equal(t, "conv-7", sessionID)
		require.Empty(t, message)
		require.Equal(t, atts, attachments)
		started = true
		return nil
	}}
	s := &service{agents: agents, store: store, mentions: mentions, ctx: t.Context(), turns: &convruntime.State{}, execution: &testExecution{
		users:  users,
		runner: runner,
	}}
	store.EXPECT().AppendConvActivity(c.ID, mock.MatchedBy(func(a db.Activity) bool {
		require.Empty(t, a.Summary)
		require.JSONEq(t, `{"text":"","attachments":[{"name":"x","path":"uploads/x","size":1}]}`, a.Detail)
		return a.Kind == "user"
	})).Return(int64(1), nil).Once()
	store.EXPECT().RenameConversation(c.ID, "附件消息").Return(nil).Once()
	store.EXPECT().TouchConversation(c.ID).Return(nil)
	agents.EXPECT().GetAgentByKey("auto").Return(&db.Agent{}, nil).Once()
	require.NoError(t, s.Send(t.Context(), c, dto.ChatInput{Message: " \n", Attachments: atts}))
	users.Wait()
	require.True(t, started)
}

func TestNewBorrowsApplicationContextWithoutInitializingDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := New(cfg)
	require.ErrorContains(t, err, "conversation runtime is not initialized")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	turns := &convruntime.State{}
	turns.MarkBusy(7)
	execution := &testExecution{}
	releaseState, err := convruntime.Bind(cfg, ctx, turns, execution)
	require.NoError(t, err)
	t.Cleanup(releaseState)
	_, err = New(cfg)
	require.ErrorContains(t, err, "side request runtime is not initialized")
	state := newSideRuns(t)
	registerSideRuns(t, cfg, state)
	startSideRun(t, state, "existing", dto.SideQuestionParent{ConversationID: 7})
	for range 2 {
		component, err := New(cfg)
		require.NoError(t, err)
		s := component.(*service)
		require.Same(t, ctx, s.ctx)
		require.Same(t, state, s.sideRuns)
		require.Same(t, turns, s.turns)
		require.Same(t, execution, s.execution)
		require.True(t, s.turns.Running([]int64{7})[7])
		count, busy := s.sideRuns.Occupancy(dto.SideQuestionParent{ConversationID: 7}.Key())
		require.Equal(t, 1, count)
		require.True(t, busy, "construction must preserve existing side requests")
		require.NotNil(t, s.mentions)
		require.Nil(t, db.GetDB())
		cancel()
		require.ErrorIs(t, s.ctx.Err(), context.Canceled)
	}
	releaseState()
	_, err = New(cfg)
	require.ErrorContains(t, err, "conversation runtime is not initialized")
}
func TestListEmptyAndRuntimeSnapshot(t *testing.T) {
	m := mocks.NewMockConversationStore(t)
	s := &service{store: m, turns: &convruntime.State{}}
	s.turns.MarkBusy(2)
	m.On("ListConversations").Return([]*db.Conversation{}, nil).Once()
	items, err := s.List(t.Context())
	require.NoError(t, err)
	require.NotNil(t, items)
	require.Empty(t, items)
	m.On("ListConversations").Return([]*db.Conversation{{ID: 1}, {ID: 2}}, nil).Once()
	items, err = s.List(t.Context())
	require.NoError(t, err)
	require.False(t, items[0].Running)
	require.True(t, items[1].Running)
	require.Error(t, (&service{}).Ready(t.Context()))
}

func newSideRuns(t *testing.T) *sideruntime.State {
	t.Helper()
	users := &lifecycle.Group{}
	state := sideruntime.New(t.Context(), users)
	t.Cleanup(func() {
		state.CancelWhere(func(dto.SideQuestionParent) bool { return true })
		users.Wait()
	})
	return state
}

func startSideRun(t *testing.T, state *sideruntime.State, id string, parent dto.SideQuestionParent) context.Context {
	t.Helper()
	ctx, finish, ok := state.Begin()
	require.True(t, ok)
	started := make(chan context.Context, 1)
	cleanup := make(chan struct{})
	// Keep canceled requests registered until test cleanup, proving deletion
	// does not wait for the worker's final persistence and cleanup.
	t.Cleanup(func() { close(cleanup) })
	unlock := state.LockCommands()
	state.Start(ctx, time.Minute, id, parent, finish, func(ctx context.Context, _ context.CancelFunc) {
		started <- ctx
		<-ctx.Done()
		<-cleanup
	})
	unlock()
	select {
	case ctx := <-started:
		return ctx
	case <-time.After(time.Second):
		t.Fatal("side request did not start")
		return nil
	}
}

func registerSideRuns(t *testing.T, cfg *config.Config, state *sideruntime.State) {
	t.Helper()
	release, err := sideruntime.Bind(cfg, t.Context(), state)
	require.NoError(t, err)
	t.Cleanup(release)
}
