package llm

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/common/llmcontext"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type routeHandle struct{ taskruntime.Handle }

func (*routeHandle) TaskID() string { return "7" }

type completeProvider struct {
	llm.Provider
	call func(context.Context) error
}

func (p completeProvider) Complete(ctx context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "end", llm.Usage{}, p.call(ctx)
}

func TestCompletePublishesCommittedStateBeforeAuditAndResolvesNextProfile(t *testing.T) {
	e, env, _ := agentFixture(t)
	tasks := mockdb.NewMockTaskStore(t)
	e.taskStore = tasks
	original := &routeHandle{}
	router := e.router("7", "worker")
	old := &db.Task{ID: 7, LLMProfileIDs: []int64{1, 2}, ActiveLLMProfileID: new(int64(1)), LLMChainRevision: 4, LLMFailoverState: "original"}
	next := &db.Task{ID: 7, LLMProfileIDs: []int64{1, 2}, ActiveLLMProfileID: new(int64(2)), LLMChainRevision: 5, LLMFailoverState: "updated"}
	initial := taskruntime.LLMState{ProfileIDs: []int64{1, 2}, ActiveID: new(int64(1)), ChainRevision: 4, FailoverState: "original"}
	updated := taskruntime.LLMState{ProfileIDs: []int64{1, 2}, ActiveID: new(int64(2)), ChainRevision: 5, FailoverState: "updated"}
	var activity taskruntime.Activity
	mock.InOrder(
		tasks.EXPECT().GetTask(int64(7)).Return(old, nil).Once(),
		env.tasks.EXPECT().CommitTaskLLMState("7", initial).Return(true).Once(),
		env.tasks.EXPECT().Resolve("7").Return(original).Once(),
		tasks.EXPECT().MarkTaskLLMProfileQuotaExhaustedAtRevision(int64(7), int64(1), int64(4), "insufficient_quota").
			Return(db.TaskLLMTransition{PreviousProfileID: 1, NextProfileID: next.ActiveLLMProfileID, Advanced: true}, nil).Once(),
		tasks.EXPECT().GetTask(int64(7)).Return(next, nil).Once(),
		env.tasks.EXPECT().CommitTaskLLMState("7", updated).Return(true).Once(),
		env.engine.EXPECT().EmitActivity(mock.Anything, mock.Anything).Run(func(h taskruntime.Handle, a taskruntime.Activity) {
			require.Same(t, original, h)
			activity = a
		}).Return(dto.Activity{}).Once(),
		tasks.EXPECT().GetTask(int64(7)).Return(next, nil).Once(),
		env.tasks.EXPECT().CommitTaskLLMState("7", updated).Return(true).Once(),
		env.tasks.EXPECT().Resolve("7").Return(&routeHandle{}).Once(),
	)
	e.provByProfile[1] = &provEntry{prov: completeProvider{call: func(ctx context.Context) error {
		require.Equal(t, "7", llmcontext.TaskIDFrom(ctx))
		return errors.New("insufficient_quota")
	}}}
	attempts := 0
	e.provByProfile[2] = &provEntry{cfg: dto.ModelConfig{Retry: dto.ModelRetryConfig{StreamAttempts: 1, StreamInterval: time.Nanosecond}}, prov: completeProvider{call: func(ctx context.Context) error {
		require.Equal(t, "7", llmcontext.TaskIDFrom(ctx))
		attempts++
		if attempts == 1 {
			return errors.New("temporary network failure")
		}
		return nil
	}}}
	_, stop, _, err := router.Complete(t.Context(), llm.CompletionRequest{})
	require.NoError(t, err)
	require.Equal(t, "end", stop)
	require.Equal(t, 2, attempts)
	require.Equal(t, "llm_switch", activity.Kind)
	require.False(t, activity.IsError)
	require.Equal(t, "insufficient_quota", activity.Detail)
	require.JSONEq(t, `{"llm_transition":{"mode":"automatic","reason":"insufficient_quota","previous":{"id":1,"name":"active","format":"openai","model":"first"},"next":{"id":2,"name":"other","format":"openai","model":"second"}}}`, string(activity.Metadata))
}

func TestTaskRouterBindingChainAndFallback(t *testing.T) {
	e, env, profiles := agentFixture(t)
	tasks := mockdb.NewMockTaskStore(t)
	e.taskStore = tasks
	env.tasks.EXPECT().CommitTaskLLMState("7", mock.Anything).Return(true).Times(4)
	env.tasks.EXPECT().Resolve("7").Return(nil).Times(4)
	profiles.profiles[1].ContextWindowK = 48
	profiles.profiles[2].ContextWindowK = 96
	row := &db.Task{ID: 7, LLMProfileIDs: []int64{2, 1}, ActiveLLMProfileID: new(int64(1))}
	tasks.EXPECT().GetTask(int64(7)).Return(row, nil)
	tasks.EXPECT().TaskLLMProfiles(int64(7)).Return([]db.TaskLLMProfile{{ProfileID: 2}, {ProfileID: 1}}, nil).Once()
	quota := errors.New("insufficient_quota")
	bound := &scriptedLLMProvider{err: quota}
	e.provByProfile[2] = &provEntry{prov: bound, cfg: dto.ModelConfig{ContextWindowK: 96, MaxTokens: 20}}
	e.provByProfile[1] = &provEntry{prov: &scriptedLLMProvider{}, cfg: dto.ModelConfig{Stream: true, MaxTokens: 10}}
	e.publish(currentModel{provider: &scriptedLLMProvider{err: quota}, config: dto.ModelConfig{MaxTokens: 30}})
	binding := e.router("7", "bound")
	_, err := collectTaskLLMStream(binding.Stream(t.Context(), llm.CompletionRequest{}))
	require.ErrorIs(t, err, quota)
	require.Equal(t, 1, bound.calls)
	require.Equal(t, 96000, binding.CompactionWindow())
	require.True(t, binding.NonStreaming())
	require.Equal(t, 20, binding.MaxTokens())
	router := e.router("7", "missing")
	sel, err := router.current()
	require.NoError(t, err)
	require.EqualValues(t, 1, sel.profileID)
	require.Equal(t, 48000, router.CompactionWindow())
	require.False(t, router.NonStreaming())
	require.Equal(t, 10, router.MaxTokens())
	row.ActiveLLMProfileID = nil
	_, err = router.current()
	require.True(t, apperrors.IsTaskChainExhausted(err))
	require.Equal(t, 30, router.MaxTokens(), "read-only settings still use the best-effort fallback")
	row.LLMProfileIDs = nil
	_, _, _, err = router.Complete(t.Context(), llm.CompletionRequest{})
	require.ErrorIs(t, err, quota)
	require.False(t, apperrors.IsTaskLLMError(err))
}

func TestTaskRouterExhaustedActivityAndMissingProfile(t *testing.T) {
	e, env, _ := agentFixture(t)
	handle := &routeHandle{}
	var activity taskruntime.Activity
	env.engine.EXPECT().EmitActivity(handle, mock.Anything).Run(func(_ taskruntime.Handle, a taskruntime.Activity) {
		activity = a
	}).Return(dto.Activity{}).Once()
	router := e.router("7", "worker")
	router.emitTaskLLMTransition(handle, db.TaskLLMTransition{PreviousProfileID: 9, ChainExhausted: true}, errors.New("quota"))
	require.True(t, activity.IsError)
	require.Equal(t, "llm_failover", activity.Kind)
	require.Equal(t, "配置 #9 额度不足，配置链已耗尽", activity.Summary)
	require.JSONEq(t, `{"llm_transition":{"mode":"exhausted","reason":"quota","previous":{"id":9,"name":"配置 #9","format":"","model":""}}}`, string(activity.Metadata))
}

func TestTaskRetryCancellationDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		provider := &scriptedLLMProvider{err: errors.New("temporary network error")}
		hooks := taskLLMStreamHooks{current: func() (taskLLMSelection, error) {
			return taskLLMSelection{provider: provider}, nil
		}}
		done := make(chan error, 1)
		go func() {
			_, _, _, err := completeTaskLLM(ctx, "7", llm.CompletionRequest{}, hooks)
			done <- err
		}()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-done, provider.err)
		require.Equal(t, 1, provider.calls)
	})
}
