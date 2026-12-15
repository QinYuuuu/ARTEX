package server

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/require"
)

func TestEngineLLMRetryPolicy(t *testing.T) {
	engine := newEngine()
	retries, backoff := engine.modelErrorRetryPolicy()
	require.Equal(t, modelErrorRetries, retries)
	require.Equal(t, modelErrorRetryBackoff, backoff)
	require.Equal(t, defaultEmptyTurnNudges, engine.emptyTurnNudgeLimit())

	engine.retryRules = func() (dto.RetryRule, dto.RetryRule) {
		return dto.RetryRule{Attempts: 4, IntervalMS: 250}, dto.RetryRule{Attempts: -1}
	}
	retries, backoff = engine.modelErrorRetryPolicy()
	require.Equal(t, 4, retries)
	require.Equal(t, 250*time.Millisecond, backoff)
	require.Zero(t, engine.emptyTurnNudgeLimit())
}

func TestEngineActivityUsesCapturedTaskAndExploration(t *testing.T) {
	// A caller can wrap a handle without depending on its private implementation.
	type wrapped struct{ taskruntime.Handle }
	task := &wrapped{newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})}
	other := newTestHandle(dto.TaskInfo{ID: "8", ExplorationID: 80})
	engine := newEngine()
	engine.Registry = registryForTest("7", task, other)
	store := mockcomponent.NewMockActivityWriter(t)
	store.EXPECT().Append(task.Info(), dto.ActivityEvent{Kind: "text", Summary: "event"}).Return(int64(42), nil).Once()
	engine.events.Writer = store
	events, unsubscribe := engine.events.Subscribe("7")
	defer unsubscribe()
	captured := engine.Registry.Resolve("active")
	require.True(t, engine.Registry.SelectActive("8"))

	result := engine.EmitActivity(captured, taskruntime.Activity{Kind: "text", Summary: "event"})
	require.EqualValues(t, 42, result.Seq)
	require.Len(t, events, 1)
	require.Equal(t, result.Seq, (<-events).ID)
	require.NotZero(t, engine.LastActivity("7"))
	require.Zero(t, engine.LastActivity("8"))
}

func TestEngineDetachedClaimFailureReleasesOperation(t *testing.T) {
	e := newEngine()
	intents := mockcomponent.NewMockTaskIntents(t)
	e.intents = intents
	e.SetAuthoritativeAgentResolver(func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return nil, &agent.Worker{}
	})
	task := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})
	failure := errors.New("claim failed")
	intents.EXPECT().ClaimPaused(int64(70), int64(10)).Run(func(int64, int64) {
		require.EqualValues(t, 1, e.InflightCount("7"))
	}).Return(nil, failure).Once()
	err := e.runDetachedIntent(t.Context(), task, 10, "request", "message", "resolved")
	require.ErrorIs(t, err, failure)
	require.Zero(t, e.InflightCount("7"))
	require.Empty(t, task.Wakeups())
}

func TestEngineActiveLLMCallsConcurrent(t *testing.T) {
	e := newEngine()
	const taskID = "42"
	const calls = 64

	var started sync.WaitGroup
	var release sync.WaitGroup
	var finished sync.WaitGroup
	started.Add(calls)
	finished.Add(calls)
	release.Add(1)
	for range calls {
		go func() {
			defer finished.Done()
			e.BeginLLMCall(taskID)
			started.Done()
			release.Wait()
			e.EndLLMCall(taskID)
		}()
	}
	started.Wait()
	if got := e.ActiveLLMCalls(taskID); got != calls {
		t.Fatalf("active calls = %d, want %d", got, calls)
	}
	release.Done()
	finished.Wait()
	if got := e.ActiveLLMCalls(taskID); got != 0 {
		t.Fatalf("active calls after completion = %d, want 0", got)
	}

	// A defensive extra end must never expose a negative UI count.
	e.EndLLMCall(taskID)
	if got := e.ActiveLLMCalls(taskID); got != 0 {
		t.Fatalf("active calls after extra end = %d, want 0", got)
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

// Keep admission tests on the already-started path without starting agents.
func startIdleTask(t *testing.T, e *Engine, task taskruntime.Handle) {
	t.Helper()
	require.True(t, e.StartLoops(t.Context(), task, nil, func(ctx context.Context) { <-ctx.Done() }))
	t.Cleanup(func() { e.StopTask(task.TaskID()) })
}

// Install the barrier between the worker's initial pause check and admission.
type deletingOnRead struct {
	taskruntime.Handle
	once  sync.Once
	begin func()
}

func (h *deletingOnRead) LifecycleState() taskruntime.LifecycleState {
	h.once.Do(h.begin)
	return h.Handle.LifecycleState()
}

func TestWorkerLoopSurvivesRolledBackDeletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		task := &deletingOnRead{
			Handle: newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70}),
			begin:  func() { e.BeginDelete("7") },
		}
		e.Registry = registryForTest("7", task)
		intents := mockcomponent.NewMockTaskIntents(t)
		e.intents = intents
		e.SetAuthoritativeAgentResolver(func(taskruntime.Handle) (*agent.Planner, *agent.Worker) { return nil, &agent.Worker{} })
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		intents.EXPECT().ClaimNext(int64(70), "worker").Run(func(int64, string) { cancel() }).Return(nil).Once()
		go e.workerLoop(ctx, task, "worker")
		synctest.Wait()
		require.True(t, e.IsDeleting("7"))
		require.Zero(t, e.InflightCount("7"))
		e.AbortDelete("7", false)
		time.Sleep(time.Second)
		synctest.Wait()
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.Zero(t, e.InflightCount("7"))
	})
}
