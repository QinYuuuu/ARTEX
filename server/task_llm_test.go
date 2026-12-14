package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestEngineReadyForTaskOverride(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	if e.Ready() {
		t.Fatal("engine without a global provider must not be globally ready")
	}
	e.SetAuthoritativeAgentResolver(func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	})
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("task-specific provider chain must make that task ready")
	}
}

func TestAuthoritativeTaskResolverDoesNotFallBackWhenChainUnavailable(t *testing.T) {
	t.Parallel()
	e := &Engine{}
	e.SetAuthoritativeAgentResolver(func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	})
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("an available authoritative chain should make the task ready")
	}
	e.SetAuthoritativeAgentResolver(func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return nil, nil
	})
	if e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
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
	llmStore := db.NewLLMStoreWithDB(s.pg)
	profileID, err := llmStore.SaveProfile(&db.LLMProfile{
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
		_ = llmStore.DeleteProfileContext(context.Background(), profileID)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{})
		_ = llmStore.DeleteProfileContext(context.Background(), profileID)
	})

	nodeStore := db.NewExplorationNodeStoreWithDB(s.pg)
	intentID, err := nodeStore.AddIntent(task.Info().ExplorationID, map[string]any{"action": "retry after fallback"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	taskID := mustTaskID(t, task.TaskID())
	persisted, err := s.taskStore.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if transition, err := s.taskStore.MarkTaskLLMProfileQuotaExhaustedAtRevision(taskID, profileID, persisted.LLMChainRevision, "insufficient_quota"); err != nil || !transition.ChainExhausted {
		t.Fatalf("exhaust task chain: transition=%+v err=%v", transition, err)
	}
	if err := nodeStore.SetIntentBlockedReason(task.Info().ExplorationID, intentID, db.IntentBlockedLLMQuota); err != nil {
		t.Fatal(err)
	}
	if err := taskruntime.ApplyPause(s.taskRegistry(), s.taskStorage(), task.TaskID()); err != nil {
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
	before := s.agents.AgentsForTask(task.TaskID())
	if before != s.agents.AgentsForTask(task.TaskID()) {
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

	if before == s.agents.AgentsForTask(task.TaskID()) {
		t.Fatal("profile deletion did not invalidate the engine's cached task agents")
	}
	node, err := nodeStore.GetNode(task.Info().ExplorationID, intentID)
	if err != nil {
		t.Fatal(err)
	}
	if node == nil || node.State != "open" || node.BlockedReason != "" {
		t.Fatalf("quota-blocked intent was not reopened: %+v", node)
	}
	if !task.SnapshotLifecycle().Paused {
		t.Fatal("profile deletion must not resume a paused task")
	}
	state := task.TaskLLMState()
	if len(state.ProfileIDs) != 0 || state.FailoverState != "default" {
		t.Fatalf("task did not return to fallback state: %+v", state)
	}
}
