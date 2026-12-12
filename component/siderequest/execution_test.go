package siderequest

import (
	"context"
	"errors"
	"iter"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/llmcontext"
	"github.com/Autumn-27/artex/sidequestion"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type testProvider struct {
	complete func(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error)
	stream   func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error]
}

func (p *testProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return p.complete(ctx, req)
}
func (p *testProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return p.stream(ctx, req)
}

type testModels struct {
	current, cached   dto.ModelConfig
	exists, available bool
	provider          llm.Provider
	cacheReads        int
}

func (m *testModels) LoadProfileConfig(int64) (dto.ModelConfig, bool) { return m.current, m.exists }
func (m *testModels) ProviderForProfile(int64) (llm.Provider, dto.ModelConfig, bool) {
	m.cacheReads++
	return m.provider, m.cached, m.available
}
func (m *testModels) DirectProvider() (llm.Provider, dto.ModelConfig, bool) {
	return m.provider, m.cached, m.available
}

func TestProviderValidatesPersistedAndCachedIdentity(t *testing.T) {
	cfg := dto.ModelConfig{Format: llm.FormatOpenAI, BaseURL: "http://fixture.invalid", APIKey: "test", Model: "fixture", Stream: true}
	changed := cfg
	changed.Model = "changed"
	for _, tc := range []struct {
		name                                  string
		profileID                             int64
		current, cached                       dto.ModelConfig
		exists, available, nilProvider, valid bool
		cacheReads                            int
	}{
		{name: "profile", profileID: 7, current: cfg, cached: cfg, exists: true, available: true, valid: true, cacheReads: 1},
		{name: "deleted profile rejects cached provider", profileID: 7, cached: cfg, available: true},
		{name: "changed profile rejects cached provider", profileID: 7, current: changed, cached: cfg, exists: true, available: true},
		{name: "stale cache", profileID: 7, current: cfg, cached: changed, exists: true, available: true, cacheReads: 1},
		{name: "unavailable profile", profileID: 7, current: cfg, cached: cfg, exists: true, cacheReads: 1},
		{name: "direct", cached: cfg, available: true, valid: true},
		{name: "changed direct", cached: changed, available: true},
		{name: "unavailable direct", cached: cfg},
		{name: "nil provider", cached: cfg, available: true, nilProvider: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			models := &testModels{current: tc.current, cached: tc.cached, exists: tc.exists, available: tc.available}
			if !tc.nilProvider {
				models.provider = &testProvider{}
			}
			s := &execution{models: models}
			got, err := s.Provider(sidequestion.ModelForConfig(cfg, tc.profileID, "fixture"))
			if tc.valid {
				require.NoError(t, err)
				require.Same(t, models.provider, got)
			} else {
				require.Nil(t, got)
				require.EqualError(t, err, "模型配置已删除或变化，请先运行主 Agent 更新上下文")
			}
			require.Equal(t, tc.cacheReads, models.cacheReads)
		})
	}
}

func executionFixture(t *testing.T) (*execution, *mockdb.MockSideRequestStore, dto.SideRequest, dto.SideQuestionSnapshot) {
	t.Helper()
	store := mockdb.NewMockSideRequestStore(t)
	e := dto.SideRequest{ID: "answer", SessionKey: "task-42-exp-8", Generation: 3, Ordinal: 20, Status: "running"}
	snap := dto.SideQuestionSnapshot{Parent: dto.SideQuestionParent{TaskID: 42, ExplorationID: 8}, Model: dto.SideQuestionModel{WindowTokens: 200000}, Request: llm.CompletionRequest{Messages: []llm.Message{llm.UserText("main context")}}}
	return &execution{store: store, outputTokens: 1024}, store, e, snap
}

func TestRunPersistsAnswerUsageAndRetriesFinalWrite(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "stream"}[streaming], func(t *testing.T) {
			s, store, e, snap := executionFixture(t)
			snap.Model.Streaming = streaming
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			store.EXPECT().Memory(mock.Anything, e).Return(dto.SideQuestionMemory{Through: 6}, nil).Once()
			store.EXPECT().ReplayPage(mock.Anything, admittedRequest(e), int64(6)).Return(nil, nil).Once()
			var writes []dto.SideRequest
			finalAttempts := 0
			store.EXPECT().Update(mock.Anything, mock.Anything).RunAndReturn(func(writeCtx context.Context, row dto.SideRequest) (bool, error) {
				require.NoError(t, writeCtx.Err())
				deadline, ok := writeCtx.Deadline()
				require.True(t, ok)
				require.InDelta(t, 3, time.Until(deadline).Seconds(), 0.5)
				writes = append(writes, row)
				if row.Status != "running" {
					finalAttempts++
					if finalAttempts < 3 {
						return false, errors.New("temporary storage failure")
					}
				}
				return true, nil
			})
			checkRequest := func(ctx context.Context, req llm.CompletionRequest) {
				require.Equal(t, "42", llmcontext.TaskIDFrom(ctx))
				require.Equal(t, 1024, req.MaxTokens)
				require.Contains(t, req.Messages[len(req.Messages)-1].Text(), "expanded question")
			}
			provider := &testProvider{
				complete: func(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
					checkRequest(ctx, req)
					return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("answer")}}, "end_turn", llm.Usage{InputTokens: 19, OutputTokens: 4}, nil
				},
				stream: func(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
					checkRequest(ctx, req)
					return func(y func(llm.StreamEvent, error) bool) {
						for _, event := range []llm.StreamEvent{{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 19}}, {Type: llm.SETextDelta, Text: "answer"}, {Type: llm.SEMessageDelta, Usage: llm.Usage{OutputTokens: 4}}, {Type: llm.SEMessageStop}} {
							if !y(event, nil) {
								return
							}
						}
					}
				},
			}
			s.Run(ctx, cancel, e, snap.Parent, provider, snap, "expanded question")
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			require.Equal(t, 3, finalAttempts)
			final := writes[len(writes)-1]
			require.Equal(t, "completed", final.Status)
			require.Equal(t, "answer", final.Answer)
			require.Equal(t, llm.Usage{InputTokens: 19, OutputTokens: 4}, final.Usage)
			require.Equal(t, "answering", final.Context.Phase)
			for i, row := range writes {
				require.EqualValues(t, i+1, row.Sequence)
			}
		})
	}
}

func TestRunTerminalErrorsPersistOutsideCancelledContext(t *testing.T) {
	for _, tc := range []struct {
		name, status, message string
		cancelled, expired    bool
		memoryErr, replayErr  error
	}{
		{name: "cancelled", cancelled: true, status: "cancelled", message: "回答已停止"},
		{name: "deadline", expired: true, status: "failed", message: "旁路回答超过 120 秒，已停止"},
		{name: "memory", memoryErr: errors.New("memory failure"), status: "failed", message: "memory failure"},
		{name: "replay", replayErr: errors.New("replay failure"), status: "failed", message: "replay failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store, e, snap := executionFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			if tc.expired {
				cancel()
				ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			}
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			store.EXPECT().Memory(mock.Anything, e).Return(dto.SideQuestionMemory{}, tc.memoryErr).Once()
			if tc.replayErr != nil {
				store.EXPECT().ReplayPage(mock.Anything, admittedRequest(e), int64(0)).Return(nil, tc.replayErr).Once()
			}
			var final dto.SideRequest
			store.EXPECT().Update(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, row dto.SideRequest) (bool, error) {
				require.NoError(t, ctx.Err())
				final = row
				return true, nil
			})
			s.Run(ctx, cancel, e, snap.Parent, &testProvider{}, snap, "question")
			require.Equal(t, tc.status, final.Status)
			require.Equal(t, tc.message, final.Error)
		})
	}
}

func TestRunCancelsBlockedProviderWhenPersistedRequestDisappears(t *testing.T) {
	s, store, e, snap := executionFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	store.EXPECT().Memory(mock.Anything, e).Return(dto.SideQuestionMemory{}, nil).Once()
	store.EXPECT().ReplayPage(mock.Anything, admittedRequest(e), int64(0)).Return(nil, nil).Once()
	store.EXPECT().Request(mock.Anything, e.ID).Return(nil, nil).Once()
	var final dto.SideRequest
	store.EXPECT().Update(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, row dto.SideRequest) (bool, error) {
		require.NoError(t, ctx.Err())
		final = row
		return true, nil
	})
	provider := &testProvider{complete: func(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		<-ctx.Done()
		return llm.Message{}, "", llm.Usage{InputTokens: 19}, ctx.Err()
	}}
	s.Run(ctx, cancel, e, snap.Parent, provider, snap, "question")
	require.Equal(t, "cancelled", final.Status)
	require.Equal(t, 19, final.Usage.InputTokens)
}

// Replay and summary writes retain the admitted identity while progress updates
// legitimately change the sequence, phase and usage fields.
func admittedRequest(e dto.SideRequest) any {
	return mock.MatchedBy(func(got dto.SideRequest) bool {
		return got.ID == e.ID && got.SessionKey == e.SessionKey && got.Generation == e.Generation && got.Ordinal == e.Ordinal
	})
}

func TestRunSavesSummaryForAdmittedGeneration(t *testing.T) {
	s, store, e, snap := executionFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store.EXPECT().Memory(mock.Anything, e).Return(dto.SideQuestionMemory{}, nil).Once()
	rows := make([]dto.SideRequest, sidequestion.MaxRecentExchanges+1)
	for i := range rows {
		rows[i] = dto.SideRequest{Ordinal: int64(i + 1), Status: "completed", Question: "past question", Answer: "past answer"}
	}
	store.EXPECT().ReplayPage(mock.Anything, admittedRequest(e), int64(0)).Return(rows, nil).Once()
	failure := errors.New("summary persistence failure")
	store.EXPECT().SaveMemory(mock.Anything, admittedRequest(e), mock.MatchedBy(func(m dto.SideQuestionMemory) bool {
		return m.History == "history summary" && m.Through == 1
	})).Return(failure).Once()
	var final dto.SideRequest
	store.EXPECT().Update(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, row dto.SideRequest) (bool, error) { final = row; return true, nil })
	provider := &testProvider{complete: func(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("history summary")}}, "end_turn", llm.Usage{InputTokens: 13}, nil
	}}
	s.Run(ctx, cancel, e, snap.Parent, provider, snap, "question")
	require.Equal(t, "failed", final.Status)
	require.Equal(t, failure.Error(), final.Error)
	require.Equal(t, 13, final.Usage.InputTokens)
}
