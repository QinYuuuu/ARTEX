package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	llmcomponent "github.com/Autumn-27/artex/component/llm"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

func TestTaskDTOUsesEmptyArrays(t *testing.T) {
	t.Parallel()
	dto := (&Task{ID: "7"}).TaskSnapshot("created")
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"source_task_ids", "llm_profile_ids"} {
		value, ok := payload[field].([]any)
		if !ok || len(value) != 0 {
			t.Fatalf("%s must serialize as [], payload=%s", field, raw)
		}
	}
}

func TestTaskLLMStateSnapshotIsConcurrentAndDetached(t *testing.T) {
	t.Parallel()
	task := &Task{ID: "7"}
	engine := newEngine()
	var wg sync.WaitGroup
	for writer := 0; writer < 2; writer++ {
		wg.Add(1)
		go func(offset int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				id := int64(offset*1000 + i + 1)
				task.SetTaskLLMState(taskruntime.LLMState{ProfileID: &id, ActiveID: &id, ProfileIDs: []int64{id, id + 1}, ChainRevision: int64(i), FailoverState: "ready"})
			}
		}(writer)
	}
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				state := task.TaskLLMState()
				if len(state.ProfileIDs) > 0 {
					state.ProfileIDs[0] = -1
				}
				_ = taskruntime.Snapshot(task, engine)
			}
		}()
	}
	wg.Wait()
	state := task.TaskLLMState()
	if len(state.ProfileIDs) != 2 || state.ProfileIDs[0] <= 0 {
		t.Fatalf("snapshot mutation leaked into task state: %+v", state)
	}
}

func TestTaskLLMStateRejectsOlderRevision(t *testing.T) {
	t.Parallel()
	task := &Task{ID: "7"}
	current := int64(22)
	stale := int64(11)
	task.SetTaskLLMState(taskruntime.LLMState{
		ProfileID: &current, ActiveID: &current, ProfileIDs: []int64{current}, ChainRevision: 2, FailoverState: "ready",
	})
	task.SetTaskLLMState(taskruntime.LLMState{
		ProfileID: &stale, ActiveID: &stale, ProfileIDs: []int64{stale}, ChainRevision: 1, FailoverState: "ready", FailoverReason: "stale",
	})
	state := task.TaskLLMState()
	if state.ChainRevision != 2 || state.ActiveID == nil || *state.ActiveID != current ||
		len(state.ProfileIDs) != 1 || state.ProfileIDs[0] != current || state.FailoverReason != "" {
		t.Fatalf("older LLM snapshot overwrote current state: %+v", state)
	}
}

func TestEngineReadyForTaskOverride(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	if e.Ready() {
		t.Fatal("engine without a global provider must not be globally ready")
	}
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	})
	if !e.ReadyFor(&Task{ID: "7"}) {
		t.Fatal("task-specific provider chain must make that task ready")
	}
}

func TestResolvedTaskStatusKeepsExhaustedStartedTaskRunning(t *testing.T) {
	t.Parallel()
	engine := newEngine()
	engine.started.Store("7", true)
	task := taskWithLifecycleForTest(&Task{ID: "7"}, taskruntime.LifecycleSnapshot{Status: "running"})
	profileID := int64(11)
	task.SetTaskLLMState(taskruntime.LLMState{
		ProfileID: &profileID, ProfileIDs: []int64{profileID}, ChainRevision: 1,
		FailoverState: "chain_exhausted", FailoverReason: "quota exhausted",
	})
	if got := taskruntime.Snapshot(task, engine).Status; got != "running" {
		t.Fatalf("exhausted started status=%q, want running", got)
	}
	task.state.UpdateLifecycle(func(state *taskruntime.LifecycleSnapshot) { state.Paused = true })
	if got := taskruntime.Snapshot(task, engine).Status; got != "paused" {
		t.Fatalf("paused exhausted status=%q, want paused", got)
	}
}

func TestAuthoritativeTaskResolverDoesNotFallBackWhenChainUnavailable(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	})
	if !e.ReadyFor(&Task{ID: "7"}) {
		t.Fatal("an available authoritative chain should make the task ready")
	}
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) {
		return nil, nil
	})
	if e.ReadyFor(&Task{ID: "7"}) {
		t.Fatal("unavailable authoritative task chain must not fall back to global provider")
	}
}

func TestProfileDeleteRestoresQuotaBlockedIntentWhenFallbackAvailable(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer s.shutdownForTest()

	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("exhausted task must not call a model")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer local.Close()
	profileID, err := s.pg.SaveProfile(&db.LLMProfile{
		Name:    fmt.Sprintf("delete-quota-fallback-%d", time.Now().UnixNano()),
		Format:  "openai",
		Model:   "test-model",
		APIKey:  "test-key",
		BaseURL: local.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.createTaskWithOptions("quota fallback", "resume intent", db.TaskCreateOptions{
		LLMProfileIDs: []int64{profileID},
	})
	if err != nil {
		_ = s.pg.DeleteProfile(profileID)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.deleteTestTask(task.ID, dto.TaskDeleteOptions{})
		_ = s.pg.DeleteProfile(profileID)
	})

	intentID, err := task.Store.AddIntent(map[string]any{"action": "retry after fallback"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	taskID := mustTaskID(t, task.ID)
	persisted, err := s.taskStore.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if transition, err := s.taskStore.MarkTaskLLMProfileQuotaExhaustedAtRevision(taskID, profileID, persisted.LLMChainRevision, "insufficient_quota"); err != nil || !transition.ChainExhausted {
		t.Fatalf("exhaust task chain: transition=%+v err=%v", transition, err)
	}
	if err := task.Store.SetIntentBlockedReason(intentID, db.IntentBlockedLLMQuota); err != nil {
		t.Fatal(err)
	}
	if err := taskruntime.ApplyPause(s.taskRegistry(), s.taskStorage(), task.ID); err != nil {
		t.Fatal(err)
	}

	// Removing the final explicit entry restores the legacy/global fallback. The
	// post-delete sync must reopen only quota-blocked work without unpausing it.
	s.engine = s.buildEngine()
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.agents.Apply(llmruntime.ConfigFrom(dto.LLMConfig{Provider: "openai", Model: "fallback", APIKey: "test-key", BaseURL: local.URL}), ""); err != nil {
		t.Fatal(err)
	}
	before := s.agents.AgentsForTask(task.ID)
	if before != s.agents.AgentsForTask(task.ID) {
		t.Fatal("task agents were rebuilt before profile deletion")
	}
	// A real exhausted selection must be recognized through wrapping by the engine.
	_, _, _, routeErr := before.Goals.Complete(t.Context(), llm.CompletionRequest{})
	if !llmruntime.IsChainExhausted(routeErr) || retryableWorkerModelError(harness.ReasonModelError, fmt.Errorf("wrapped: %w", routeErr)) {
		t.Fatalf("exhausted chain must not trigger worker replay: %v", routeErr)
	}
	if !retryableWorkerModelError(harness.ReasonModelError, errors.New("temporary network error")) {
		t.Fatal("ordinary model errors should retain the existing worker retry behavior")
	}
	service, err := llmcomponent.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteProfile(t.Context(), profileID); err != nil {
		t.Fatal(err)
	}

	if before == s.agents.AgentsForTask(task.ID) {
		t.Fatal("profile deletion did not invalidate the engine's cached task agents")
	}
	node, err := task.Store.GetNode(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if node == nil || node.State != "open" || node.BlockedReason != "" {
		t.Fatalf("quota-blocked intent was not reopened: %+v", node)
	}
	if !task.state.SnapshotLifecycle().Paused {
		t.Fatal("profile deletion must not resume a paused task")
	}
	state := task.TaskLLMState()
	if len(state.ProfileIDs) != 0 || state.FailoverState != "default" {
		t.Fatalf("task did not return to fallback state: %+v", state)
	}
}
