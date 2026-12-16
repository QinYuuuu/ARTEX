package task

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/require"
)

func newTestHandle(info dto.TaskInfo) taskstate.Handle {
	return taskstate.NewHandle(info, LifecycleSnapshot{}, LLMState{}, nil)
}

func testWorkers() *workers {
	runs := newRuns()
	runs.Index = &taskstate.Index{}
	return &workers{resources: &loopResources{Runs: runs, Deadlines: &deadlines{Runs: runs}}, control: &workControl{}}
}

func TestDetachedClaimFailureReleasesOperation(t *testing.T) {
	e := testWorkers()
	intents := mockcomponent.NewMockTaskIntents(t)
	e.resources.Intents = intents
	e.resources.Resolve = func(taskstate.Handle) (*agent.Planner, *agent.Worker) {
		return nil, &agent.Worker{}
	}
	task := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})
	failure := errors.New("claim failed")
	intents.EXPECT().ClaimPaused(int64(70), int64(10)).Run(func(int64, int64) {
		require.EqualValues(t, 1, e.resources.Runs.InflightCount("7"))
	}).Return(nil, failure).Once()
	err := e.RunDetachedIntent(t.Context(), task, 10, "request", "message", "resolved")
	require.ErrorIs(t, err, failure)
	require.Zero(t, e.resources.Runs.InflightCount("7"))
	require.Empty(t, task.Wakeups())
}

// Install the barrier between the worker's initial pause check and admission.
type deletingOnRead struct {
	taskstate.Handle
	once  sync.Once
	begin func()
}

func (h *deletingOnRead) LifecycleState() LifecycleState {
	h.once.Do(h.begin)
	return h.Handle.LifecycleState()
}

func TestWorkerLoopSurvivesRolledBackDeletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := testWorkers()
		task := &deletingOnRead{
			Handle: newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70}),
			begin:  func() { e.resources.Runs.BeginDelete("7") },
		}
		e.resources.Runs.Index.Write(func(w taskstate.Writer) { w.Put(task) })
		intents := mockcomponent.NewMockTaskIntents(t)
		e.resources.Intents = intents
		e.resources.Resolve = func(taskstate.Handle) (*agent.Planner, *agent.Worker) { return nil, &agent.Worker{} }
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		intents.EXPECT().ClaimNext(int64(70), "worker").Run(func(int64, string) { cancel() }).Return(nil).Once()
		go e.Loop(ctx, task, "worker")
		synctest.Wait()
		require.True(t, e.resources.Runs.IsDeleting("7"))
		require.Zero(t, e.resources.Runs.InflightCount("7"))
		e.resources.Runs.AbortDelete("7", false)
		time.Sleep(time.Second)
		synctest.Wait()
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.Zero(t, e.resources.Runs.InflightCount("7"))
	})
}

func TestTaskPauseCauseSurvivesImmediateResume(t *testing.T) {
	e := newRuns()
	task := newTestHandle(dto.TaskInfo{ID: "t1"})
	old := e.ExecContext(context.Background(), task.TaskID())
	e.Pause(task.TaskID(), agent.AbortPausedByUser)
	e.Resume(task)
	if e.IsPaused(task.TaskID()) {
		t.Fatal("resume did not clear the task pause flag")
	}
	if old.Err() == nil || !taskExecutionPaused(context.Cause(old)) {
		t.Fatalf("old execution cause=%v was not retained as a task pause", context.Cause(old))
	}
	if taskExecutionPaused(agent.AbortGoalMet) {
		t.Fatal("goal completion was misclassified as a task pause")
	}
}

func TestDeleteCancellationReturnsRunningIntentToFrontier(t *testing.T) {
	if !taskExecutionPaused(agent.AbortTaskDeleted) {
		t.Fatal("delete cancellation must settle a running intent as open so AbortDelete can resume it")
	}
	if taskExecutionPaused(agent.AbortGoalMet) {
		t.Fatal("terminal task cancellation must not reopen completed work")
	}
}

func TestPauseCancelsWithNamedCause(t *testing.T) {
	e := newRuns()
	execCtx := e.ExecContext(context.Background(), "t1")
	workCtx, workCancel := context.WithCancelCause(execCtx)
	defer workCancel(nil)
	e.Pause("t1", agent.AbortPausedByUser)
	if code, _, _, _ := agent.AbortReason(workCtx); code != "paused_by_user" {
		t.Fatalf("code=%q, want paused_by_user", code)
	}
}

func TestSettleDrainAndGoalMetCausesAreDistinct(t *testing.T) {
	for _, tc := range []struct {
		cause *agent.AbortCause
		code  string
	}{
		{agent.AbortSettleDrainTimeout, "settle_drain_timeout"},
		{agent.AbortGoalMet, "goal_met"},
	} {
		e := newRuns()
		ctx := e.ExecContext(context.Background(), "t1")
		e.CancelExec("t1", tc.cause)
		if code, _, _, _ := agent.AbortReason(ctx); code != tc.code {
			t.Fatalf("code=%q, want %q", code, tc.code)
		}
	}
}

func TestWorkerLLMRetryPolicy(t *testing.T) {
	workers := &workers{}
	retries, backoff := workers.modelErrorRetryPolicy()
	require.Equal(t, modelErrorRetries, retries)
	require.Equal(t, modelErrorRetryBackoff, backoff)
	require.Equal(t, defaultEmptyTurnNudges, workers.emptyTurnNudgeLimit())

	profiles := mockdb.NewMockLLMStore(t)
	workers.profiles = profiles
	profiles.EXPECT().LLMRetryPolicy().Return(db.LLMRetryPolicy{
		Intent: db.RetryRule{Attempts: 4, IntervalMS: 250}, Empty: db.RetryRule{Attempts: -1},
	}).Twice()
	retries, backoff = workers.modelErrorRetryPolicy()
	require.Equal(t, 4, retries)
	require.Equal(t, 250*time.Millisecond, backoff)
	require.Zero(t, workers.emptyTurnNudgeLimit())

	profiles.EXPECT().LLMRetryPolicy().Return(db.LLMRetryPolicy{
		Intent: db.RetryRule{Attempts: -1}, Empty: db.RetryRule{Attempts: 3},
	}).Twice()
	retries, backoff = workers.modelErrorRetryPolicy()
	require.Zero(t, retries)
	require.Equal(t, modelErrorRetryBackoff, backoff)
	require.Equal(t, 3, workers.emptyTurnNudgeLimit())
}

func TestWorkerDoesNotReplayHandledModelFailure(t *testing.T) {
	cause := errors.New("model error")
	require.True(t, retryableWorkerModelError(harness.ReasonModelError, cause))
	for _, exhausted := range []bool{true, false} {
		err := fmt.Errorf("worker: %w", &apperrors.TaskLLMError{TaskID: "7", ChainExhausted: exhausted, Cause: cause})
		require.False(t, retryableWorkerModelError(harness.ReasonModelError, err))
		require.Equal(t, exhausted, apperrors.IsTaskChainExhausted(err))
		require.ErrorIs(t, err, cause)
	}
}

// 空转回合(仅思考、无正文无工具)的识别与续跑，见 steerHooks.Stop。

func assistantThinking(text string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: text, Signature: "sig"},
	}}
}

func TestIsThinkingOnlyTurn(t *testing.T) {
	toolUse := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
		{Type: llm.BlockThinking, Thinking: "先扫端口"},
		{Type: llm.BlockToolUse, ID: "t1", Name: "run_nuclei"},
	}}
	cases := []struct {
		name string
		msgs []llm.Message
		want bool
	}{
		{"仅思考", []llm.Message{llm.UserText("开始"), assistantThinking("想想")}, true},
		{"思考+工具", []llm.Message{llm.UserText("开始"), toolUse}, false},
		{"思考+正文", []llm.Message{assistantThinking("想想"), {
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "x"}, llm.TextBlock("结论")},
		}}, false},
		{"正文只有空白字符", []llm.Message{{
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: "x"}, llm.TextBlock("  \n ")},
		}}, true},
		{"完全空的 assistant 回合", []llm.Message{{Role: llm.RoleAssistant}}, true},
		// 工具结果是 user 角色，判定必须回溯到它前面那条 assistant，而不是就近误判。
		{"最后一条是工具结果", []llm.Message{toolUse, {
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.BlockToolResult, ToolUseID: "t1"}},
		}}, false},
		{"没有 assistant 消息", []llm.Message{llm.UserText("开始")}, false},
		{"空历史", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isThinkingOnlyTurn(c.msgs); got != c.want {
				t.Fatalf("isThinkingOnlyTurn = %v, want %v", got, c.want)
			}
		})
	}
}

// fakeHooks 是一个可编程的 inner HookRunner，用来验证 steerHooks 对 inner 决定的尊重。
type fakeHooks struct {
	prevent  bool
	blocking []string
	msg      string
}

func (f fakeHooks) PreToolUse(context.Context, string, []byte) (bool, string, []byte) {
	return false, "", nil
}
func (f fakeHooks) PostToolUse(context.Context, string, []byte, []byte, bool) {}
func (f fakeHooks) Stop(context.Context, []llm.Message) (bool, []string, string) {
	return f.prevent, f.blocking, f.msg
}

func TestSteerHooksStopNudgesEmptyTurn(t *testing.T) {
	empty := []llm.Message{assistantThinking("我应该先枚举子域名")}

	t.Run("空转回合注入续跑指令", func(t *testing.T) {
		h := steerHooks{nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges, label: "worker-1 · #1"}
		prevent, blocking, _ := h.Stop(context.Background(), empty)
		if prevent {
			t.Fatal("空转回合不应硬停")
		}
		if len(blocking) != 1 || blocking[0] != emptyTurnNudge {
			t.Fatalf("blocking = %v, want [emptyTurnNudge]", blocking)
		}
	})

	t.Run("有正文或工具时不介入", func(t *testing.T) {
		h := steerHooks{nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges}
		normal := []llm.Message{{
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{llm.TextBlock("已完成扫描，未发现开放端口")},
		}}
		if _, blocking, _ := h.Stop(context.Background(), normal); blocking != nil {
			t.Fatalf("正常收场被误判为空转: %v", blocking)
		}
		if n := h.nudges.Load(); n != 0 {
			t.Fatalf("未介入时不应计数, got %d", n)
		}
	})

	t.Run("达到上限后放行收场", func(t *testing.T) {
		const limit = 5 // 用户把「空响应重试次数」配成 5
		h := steerHooks{nudges: &atomic.Int64{}, limit: limit}
		for i := 1; i <= limit; i++ {
			if _, blocking, _ := h.Stop(context.Background(), empty); len(blocking) != 1 {
				t.Fatalf("第 %d 次应仍在配额内, blocking = %v", i, blocking)
			}
		}
		if _, blocking, _ := h.Stop(context.Background(), empty); blocking != nil {
			t.Fatalf("超出上限仍在注入: %v", blocking)
		}
	})

	// 「空响应重试次数」配 -1 = 关掉这层，emptyTurnNudgeLimit 解析成 0。
	t.Run("配置关闭时不介入", func(t *testing.T) {
		h := steerHooks{nudges: &atomic.Int64{}, limit: 0}
		if _, blocking, _ := h.Stop(context.Background(), empty); blocking != nil {
			t.Fatalf("已关闭仍在注入: %v", blocking)
		}
	})

	t.Run("inner 决定硬停时不叠加", func(t *testing.T) {
		h := steerHooks{inner: fakeHooks{prevent: true, msg: "guard 拒绝收场"}, nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges}
		prevent, blocking, msg := h.Stop(context.Background(), empty)
		if !prevent || msg != "guard 拒绝收场" || blocking != nil {
			t.Fatalf("inner 的硬停被改写: prevent=%v blocking=%v msg=%q", prevent, blocking, msg)
		}
		if n := h.nudges.Load(); n != 0 {
			t.Fatalf("让位给 inner 时不应消耗配额, got %d", n)
		}
	})

	t.Run("inner 已要续跑时不叠加", func(t *testing.T) {
		h := steerHooks{inner: fakeHooks{blocking: []string{"guard 的续跑理由"}}, nudges: &atomic.Int64{}, limit: defaultEmptyTurnNudges}
		_, blocking, _ := h.Stop(context.Background(), empty)
		if len(blocking) != 1 || blocking[0] != "guard 的续跑理由" {
			t.Fatalf("inner 的续跑消息被改写: %v", blocking)
		}
	})

	t.Run("未装计数器时行为不变", func(t *testing.T) {
		h := steerHooks{limit: defaultEmptyTurnNudges} // 例如未来其他调用点忘了传 nudges
		if _, blocking, _ := h.Stop(context.Background(), empty); blocking != nil {
			t.Fatalf("无计数器时不应注入: %v", blocking)
		}
	})
}
