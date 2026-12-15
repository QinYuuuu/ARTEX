package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	settingscomponent "github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func configureAdmissionForTest(s *Server, available func(taskruntime.Handle) bool) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := s.buildEngine()
	planner, worker := new(agent.Planner), new(agent.Worker)
	e.SetAuthoritativeAgentResolver(func(task taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		if available == nil || available(task) {
			return planner, worker
		}
		return nil, nil
	})
	s.engine = e
	s.ctx = ctx
}

func restoreConcurrencySetting(t *testing.T, s *Server) func() {
	t.Helper()
	enabled, limit := settingscomponent.New(s.resourceConfig).ConcurrencyLimit()
	if limit < 1 {
		limit = 5
	}
	return func() {
		if err := setAdmissionConcurrency(s, enabled, limit); err != nil {
			t.Errorf("restore concurrency setting: %v", err)
		}
	}
}

func TestAdmitAlreadyRunningTaskDoesNotQueueAfterLimitDecrease(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")

	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 1); err != nil {
		t.Fatal(err)
	}

	running, err := createTestTask(s, "already admitted", "accept follow-up", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := createTestTask(s, "other admitted task", "occupy lowered limit", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(running.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(holder.TaskID(), dto.TaskDeleteOptions{})
	}()

	configureAdmissionForTest(s, nil)
	// Simulate a task whose long-lived loops were admitted before the limit was
	// lowered. The other live task makes the current count exceed the new limit.
	s.engine.started.Store(running.TaskID(), true)
	queued, err := s.admitTask(running, "resume")
	if err != nil {
		t.Fatal(err)
	}
	if queued || running.SnapshotLifecycle().Queued {
		t.Fatalf("already-running task was re-queued: queued=%v task=%+v", queued, running)
	}
}

func TestAdmissionDoesNotOverwriteConcurrentTerminalStatus(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, false, 5); err != nil {
		t.Fatal(err)
	}

	task, err := createTestTask(s, "stale admission", "preserve terminal writer", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{}) }()

	// Model an Engine terminal commit after admission captured its in-memory
	// snapshot but before the scheduler UPDATE. Direct DB use intentionally leaves
	// the live handle stale at its old status for this deterministic interleaving.
	taskID, _ := strconv.ParseInt(task.TaskID(), 10, 64)
	if err := s.taskStore.SetStatus(taskID, "done"); err != nil {
		t.Fatal(err)
	}
	configureAdmissionForTest(s, nil)
	if _, err := s.admitTask(task, "resume"); err == nil {
		t.Fatal("stale admission overwrote a concurrent terminal transition")
	}
	stored, err := s.taskStore.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || stored.Status != "done" || stored.Queued || stored.Paused {
		t.Fatalf("terminal state changed by stale admission: %+v", stored)
	}
}

func TestAdmitKeepsQueuedBootstrapMode(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")

	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 1); err != nil {
		t.Fatal(err)
	}

	holder, err := createTestTask(s, "queue holder", "occupy slot", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	queuedTask, err := createTestTask(s, "queued bootstrap", "must decompose goals", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(holder.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(queuedTask.TaskID(), dto.TaskDeleteOptions{})
	}()
	if err := taskruntime.Enqueue(s.taskRegistry(), s.taskStorage(), queuedTask.TaskID(), "bootstrap"); err != nil {
		t.Fatal(err)
	}
	firstQueuedAt := queuedTask.SnapshotLifecycle().QueuedAt

	configureAdmissionForTest(s, nil)
	queued, err := s.admitTask(queuedTask, "resume")
	if err != nil {
		t.Fatal(err)
	}
	queuedState := queuedTask.SnapshotLifecycle()
	if !queued || queuedState.QueueMode != "bootstrap" || queuedState.QueuedAt != firstQueuedAt {
		t.Fatalf("re-admission changed bootstrap FIFO state: queued=%v task=%+v", queued, queuedTask)
	}
}

func TestTerminalTaskQueuedByAdmissionKeepsExecutionBarrier(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 1); err != nil {
		t.Fatal(err)
	}

	holder, err := createTestTask(s, "slot holder", "hold", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	task, err := createTestTask(s, "terminal follow-up", "must wait", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(holder.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{})
	}()
	nodeStore := db.NewExplorationNodeStoreWithDB(s.pg)
	intentID, err := nodeStore.AddIntent(task.Info().ExplorationID, map[string]any{"summary": "follow-up"}, 10, nil, "human")
	if err != nil {
		t.Fatal(err)
	}
	if err := taskruntime.SetStatus(s.taskRegistry(), s.taskStorage(), task.TaskID(), "done"); err != nil {
		t.Fatal(err)
	}

	configureAdmissionForTest(s, nil)
	queued, err := s.admitTask(task, "resume")
	if err != nil {
		t.Fatal(err)
	}
	state := task.SnapshotLifecycle()
	if !queued || !state.Queued || state.Status != "running" || !s.engine.IsPaused(task.TaskID()) {
		t.Fatalf("queued terminal admission lost gate: queued=%v task=%+v enginePaused=%v", queued, task, s.engine.IsPaused(task.TaskID()))
	}
	if execCtx := s.engine.execContextFor(context.Background(), task.TaskID()); execCtx.Err() == nil {
		t.Fatal("queued terminal task received a live execution context")
	}
	node, err := nodeStore.GetNode(task.Info().ExplorationID, intentID)
	if err != nil || node == nil || node.State != "open" {
		t.Fatalf("queued intent changed before admission: node=%+v err=%v", node, err)
	}
}

func TestTimedOutTaskRevivalResetsClockAndSettlingAcrossFIFO(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 1); err != nil {
		t.Fatal(err)
	}

	holder, err := createTestTask(s, "timeout revival holder", "occupy slot", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	task, err := createTestTask(s, "timed out follow-up", "run with a fresh clock", nil, 120, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(holder.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{})
	}()
	if _, err := taskruntime.StampFirstRun(s.taskRegistry(), s.taskStorage(), task.TaskID(), task.Info().TimeoutSeconds); err != nil {
		t.Fatal(err)
	}
	oldClock := task.SnapshotLifecycle()
	if oldClock.FirstRunAt == 0 || oldClock.DeadlineAt == 0 {
		t.Fatalf("test setup did not stamp the original clock: %+v", oldClock)
	}
	if err := taskruntime.SetStatus(s.taskRegistry(), s.taskStorage(), task.TaskID(), "timeout"); err != nil {
		t.Fatal(err)
	}

	configureAdmissionForTest(s, nil)
	// A live lifecycle is required to register a replacement coordinator. Mark
	// the main loops as already started so this fixture never runs real agents.
	s.ctx = t.Context()
	s.engine.started.Store(task.TaskID(), true)
	s.engine.settling.Store(task.TaskID(), true)
	s.engine.deadline.Store(task.TaskID(), oldClock.DeadlineAt)
	s.engine.stamped.Store(task.TaskID(), true)
	s.engine.coordStarted.Store(task.TaskID(), true)

	queued, err := s.admitTask(task, "resume")
	if err != nil {
		t.Fatal(err)
	}
	queuedState := task.SnapshotLifecycle()
	if !queued || !queuedState.Queued || queuedState.Status != "running" ||
		queuedState.FirstRunAt != 0 || queuedState.DeadlineAt != 0 {
		t.Fatalf("timed-out task was not reset before FIFO wait: queued=%v state=%+v", queued, queuedState)
	}
	if s.engine.isSettling(task.TaskID()) {
		t.Fatal("timed-out task retained the old settling gate while queued")
	}
	if _, ok := s.engine.deadline.Load(task.TaskID()); ok {
		t.Fatal("timed-out task retained the old in-memory deadline")
	}
	if _, ok := s.engine.stamped.Load(task.TaskID()); ok {
		t.Fatal("timed-out task retained the old first-run stamp")
	}
	stored, err := s.taskStore.GetTask(mustTaskID(t, task.TaskID()))
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || stored.TimeoutSeconds != 120 || stored.FirstRunAt != nil || stored.DeadlineAt != nil {
		t.Fatalf("persisted timeout revival clock/config mismatch: %+v", stored)
	}

	// Release the only slot and promote the revived task. The existing-loop
	// marker keeps Agent calls out of this coordinator lifecycle test.
	s.engine.Pause(holder.TaskID(), agent.AbortPausedByUser)
	if err := taskruntime.ApplyPause(s.taskRegistry(), s.taskStorage(), holder.TaskID()); err != nil {
		t.Fatal(err)
	}
	s.reconcileConcurrency()
	runningState := task.SnapshotLifecycle()
	if runningState.Queued || runningState.Paused || s.engine.IsPaused(task.TaskID()) || s.engine.isSettling(task.TaskID()) {
		t.Fatalf("revived task did not leave FIFO ready to execute: state=%+v enginePaused=%v settling=%v",
			runningState, s.engine.IsPaused(task.TaskID()), s.engine.isSettling(task.TaskID()))
	}
	if execCtx := s.engine.execContextFor(context.Background(), task.TaskID()); execCtx.Err() != nil {
		t.Fatalf("revived task did not receive a live execution context: %v", context.Cause(execCtx))
	}
	if _, ok := s.engine.coordStarted.Load(task.TaskID()); !ok {
		t.Fatal("revived timeout task did not start a fresh deadline coordinator")
	}
}

func TestQueuedTaskCanPauseAndResumeAtFIFOTail(t *testing.T) {
	t.Setenv("ARTEX_PG_DSN", tests.StartPostgres(t).DSN)
	s := newTestServer(t, t.TempDir(), "")
	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 1); err != nil {
		t.Fatal(err)
	}

	holder, err := createTestTask(s, "slot holder", "hold", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	task, err := createTestTask(s, "pause queued", "resume later", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(holder.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{})
	}()
	configureAdmissionForTest(s, nil)
	if err := taskruntime.ApplyPause(s.taskRegistry(), s.taskStorage(), task.TaskID()); err != nil {
		t.Fatal(err)
	}
	s.engine.Pause(task.TaskID(), agent.AbortPausedByUser)
	tasks := taskComponentForTest(t, s)

	first, err := tasks.Control(t.Context(), task.TaskID(), "resume")
	if err != nil || !first.Queued || task.SnapshotLifecycle().QueuedAt == 0 {
		t.Fatalf("first resume: result=%+v task=%+v err=%v", first, task, err)
	}
	firstQueuedAt := task.SnapshotLifecycle().QueuedAt
	if _, err := tasks.Control(t.Context(), task.TaskID(), "pause"); err != nil {
		t.Fatal(err)
	}
	pausedState := task.SnapshotLifecycle()
	if !pausedState.Paused || pausedState.Queued || pausedState.QueuedAt != 0 {
		t.Fatalf("pause did not leave queue: %+v", task)
	}
	time.Sleep(2 * time.Millisecond)
	second, err := tasks.Control(t.Context(), task.TaskID(), "resume")
	if err != nil || !second.Queued {
		t.Fatalf("second resume: result=%+v task=%+v err=%v", second, task, err)
	}
	resumedState := task.SnapshotLifecycle()
	if resumedState.QueuedAt <= firstQueuedAt {
		t.Fatalf("resumed task did not move to FIFO tail: first=%d second=%d", firstQueuedAt, resumedState.QueuedAt)
	}
}

func TestReadyFIFOIsAdmittedBeforeNewTask(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 2); err != nil {
		t.Fatal(err)
	}

	holder, err := createTestTask(s, "slot holder", "hold", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	older, err := createTestTask(s, "older queued", "first", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	incoming, err := createTestTask(s, "new admission", "second", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(holder.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(older.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(incoming.TaskID(), dto.TaskDeleteOptions{})
	}()
	configureAdmissionForTest(s, nil)
	if err := taskruntime.Enqueue(s.taskRegistry(), s.taskStorage(), older.TaskID(), "resume"); err != nil {
		t.Fatal(err)
	}
	s.engine.Pause(older.TaskID(), agent.AbortPausedByOrchestrator)

	queued, err := s.admitTask(incoming, "resume")
	if err != nil {
		t.Fatal(err)
	}
	if !queued || !incoming.SnapshotLifecycle().Queued || incoming.SnapshotLifecycle().QueuedAt <= older.SnapshotLifecycle().QueuedAt {
		t.Fatalf("new task bypassed ready FIFO: queued=%v older=%+v incoming=%+v", queued, older, incoming)
	}
	s.reconcileConcurrency()
	if older.SnapshotLifecycle().Queued || !incoming.SnapshotLifecycle().Queued {
		t.Fatalf("FIFO promotion order wrong: older=%+v incoming=%+v", older, incoming)
	}
}

func TestUnavailableTaskReleasesSlotForReadyQueue(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 1); err != nil {
		t.Fatal(err)
	}

	unavailable, err := createTestTask(s, "unavailable llm", "park", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := createTestTask(s, "ready queued", "run", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(unavailable.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(ready.TaskID(), dto.TaskDeleteOptions{})
	}()
	configureAdmissionForTest(s, func(task taskruntime.Handle) bool { return task.TaskID() != unavailable.TaskID() })
	s.engine.started.Store(unavailable.TaskID(), true)
	if err := taskruntime.Enqueue(s.taskRegistry(), s.taskStorage(), ready.TaskID(), "resume"); err != nil {
		t.Fatal(err)
	}
	s.engine.Pause(ready.TaskID(), agent.AbortPausedByOrchestrator)

	s.reconcileConcurrency()
	if !unavailable.SnapshotLifecycle().Queued || !s.engine.IsPaused(unavailable.TaskID()) {
		t.Fatalf("unavailable task still occupies slot: %+v", unavailable)
	}
	if ready.SnapshotLifecycle().Queued || s.engine.IsPaused(ready.TaskID()) {
		t.Fatalf("ready task was not promoted: %+v", ready)
	}
}

func TestUnavailableTaskWaitsForActiveLLMCallBeforeParking(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer restoreConcurrencySetting(t, s)()
	if err := setAdmissionConcurrency(s, true, 1); err != nil {
		t.Fatal(err)
	}

	active, err := createTestTask(s, "active profile edit", "finish current call", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := createTestTask(s, "waiting task", "respect active call", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(active.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(waiting.TaskID(), dto.TaskDeleteOptions{})
	}()

	available := map[string]bool{active.TaskID(): true, waiting.TaskID(): true}
	configureAdmissionForTest(s, func(task taskruntime.Handle) bool { return available[task.TaskID()] })
	s.engine.started.Store(active.TaskID(), true)
	if err := taskruntime.Enqueue(s.taskRegistry(), s.taskStorage(), waiting.TaskID(), "resume"); err != nil {
		t.Fatal(err)
	}
	s.engine.Pause(waiting.TaskID(), agent.AbortPausedByOrchestrator)

	// Model a manual chain edit that makes the task's next-call resolution
	// unavailable while its old provider is still serving the current call.
	s.engine.BeginLLMCall(active.TaskID())
	available[active.TaskID()] = false
	s.reconcileConcurrency()
	if active.SnapshotLifecycle().Queued || s.engine.IsPaused(active.TaskID()) {
		t.Fatalf("active LLM call was cancelled/parked after profile edit: %+v", active)
	}
	if !waiting.SnapshotLifecycle().Queued {
		t.Fatalf("waiting task bypassed active provider call: %+v", waiting)
	}

	s.engine.EndLLMCall(active.TaskID())
	s.reconcileConcurrency()
	if !active.SnapshotLifecycle().Queued || !s.engine.IsPaused(active.TaskID()) {
		t.Fatalf("unavailable task was not parked after its call ended: %+v", active)
	}
	if waiting.SnapshotLifecycle().Queued || s.engine.IsPaused(waiting.TaskID()) {
		t.Fatalf("ready FIFO task was not admitted after active call ended: %+v", waiting)
	}
}

func TestTaskLLMResolutionRejectsInvalidExplicitProfile(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")

	llmStore := db.NewLLMStoreWithDB(s.pg)
	profileID, err := llmStore.SaveProfile(&db.LLMProfile{
		Name:   fmt.Sprintf("invalid-resolution-%d", time.Now().UnixNano()),
		Format: "openai",
		Model:  "invalid-model",
		APIKey: "test-key",
		Proxy:  "invalid-proxy-without-scheme",
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.createTaskWithOptions("invalid resolution", "report unavailable", db.TaskCreateOptions{
		LLMProfileIDs: []int64{profileID},
	})
	if err != nil {
		_ = llmStore.DeleteProfileContext(context.Background(), profileID)
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{})
		_ = llmStore.DeleteProfileContext(context.Background(), profileID)
	}()

	s.engine = s.buildEngine()
	s.ctx = t.Context()
	roles, err := taskComponentForTest(t, s).LLMResolution(t.Context(), task.TaskID())
	if err != nil {
		t.Fatal(err)
	}
	got := roles.Worker
	if got.Available || got.Source != "task_chain" || got.ProfileID == nil || *got.ProfileID != profileID {
		t.Fatalf("resolution=%+v, want unavailable explicit task profile", got)
	}
}

// An Agent binding outranks the task's LLM chain; roles left unbound keep using
// the chain, so binding one role does not move the others off it.
func TestTaskLLMResolutionPrefersAgentBindingOverTaskChain(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")

	stamp := time.Now().UnixNano()
	llmStore := db.NewLLMStoreWithDB(s.pg)
	agents := db.NewAgentStoreWithDB(s.pg)
	boundID, err := llmStore.SaveProfile(&db.LLMProfile{
		Name: fmt.Sprintf("bound-resolution-%d", stamp), Format: "openai",
		Model: "bound-model", APIKey: "test-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	chainID, err := llmStore.SaveProfile(&db.LLMProfile{
		Name: fmt.Sprintf("chain-resolution-%d", stamp), Format: "openai",
		Model: "chain-model", APIKey: "test-key",
	})
	if err != nil {
		_ = llmStore.DeleteProfileContext(context.Background(), boundID)
		t.Fatal(err)
	}
	task, err := s.createTaskWithOptions("binding precedence", "prefer the bound profile", db.TaskCreateOptions{
		LLMProfileIDs: []int64{chainID},
	})
	if err != nil {
		_ = llmStore.DeleteProfileContext(context.Background(), boundID)
		_ = llmStore.DeleteProfileContext(context.Background(), chainID)
		t.Fatal(err)
	}
	defer func() {
		s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{})
		_ = agents.SetAgentLLMProfile("worker", nil)
		_ = llmStore.DeleteProfileContext(context.Background(), boundID)
		_ = llmStore.DeleteProfileContext(context.Background(), chainID)
	}()

	s.engine = s.buildEngine()
	s.ctx = t.Context()
	tasks := taskComponentForTest(t, s)
	roles, err := tasks.LLMResolution(t.Context(), task.TaskID())
	if err != nil {
		t.Fatal(err)
	}
	if got := roles.Worker; got.Source != "task_chain" || got.Model != "chain-model" {
		t.Fatalf("resolution=%+v, want the task chain while no binding exists", got)
	}

	if err := agents.SetAgentLLMProfile("worker", &boundID); err != nil {
		t.Fatal(err)
	}
	roles, err = tasks.LLMResolution(t.Context(), task.TaskID())
	if err != nil {
		t.Fatal(err)
	}
	if got := roles.Worker; !got.Available || got.Source != "agent_binding" || got.Model != "bound-model" {
		t.Fatalf("resolution=%+v, want the agent binding to outrank the task chain", got)
	}

	roles, err = tasks.LLMResolution(t.Context(), task.TaskID())
	if err != nil {
		t.Fatal(err)
	}
	if got := roles.Planner; got.Source != "task_chain" || got.Model != "chain-model" {
		t.Fatalf("resolution=%+v, want an unbound role to keep using the task chain", got)
	}
}

func TestTaskLLMResolutionReportsDatabaseFailure(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	task, err := createTestTask(s, "resolution storage failure", "return server error", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	s.engine = s.buildEngine()
	s.ctx = t.Context()
	tasks := taskComponentForTest(t, s)
	if err := s.pg.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := tasks.LLMResolution(t.Context(), task.TaskID()); err == nil {
		t.Fatal("expected database failure")
	}
}

func TestPauseTaskToolPersistsAndDequeuesTask(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	task, err := createTestTask(s, "orchestrated pause", "persist queued pause", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{}) }()
	if err := taskruntime.Enqueue(s.taskRegistry(), s.taskStorage(), task.TaskID(), "bootstrap"); err != nil {
		t.Fatal(err)
	}

	configureAdmissionForTest(s, nil)
	s.engine.Pause(task.TaskID(), agent.Causef("queued_for_admission", "queued", "test queue barrier"))
	input, err := json.Marshal(map[string]string{"task_id": task.TaskID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hostToolForTest(t, s, "pause_task").Call(context.Background(), input, nil); err != nil {
		t.Fatal(err)
	}
	state := task.SnapshotLifecycle()
	if !state.Paused || state.Queued || state.QueueMode != "bootstrap" || !s.engine.IsPaused(task.TaskID()) {
		t.Fatalf("tool pause did not persist/dequeue task: %+v enginePaused=%v", task, s.engine.IsPaused(task.TaskID()))
	}
	stored, err := s.taskStore.GetTask(mustTaskID(t, task.TaskID()))
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || !stored.Paused || stored.Queued {
		t.Fatalf("stored task=%+v, want paused and dequeued", stored)
	}
}

func TestPauseTaskToolUsesOrchestratorCancellationCause(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	task, err := createTestTask(s, "orchestrated pause cause", "keep audit reason", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.deleteTestTask(task.TaskID(), dto.TaskDeleteOptions{}) }()

	configureAdmissionForTest(s, nil)
	execCtx := s.engine.execContextFor(context.Background(), task.TaskID())
	input, err := json.Marshal(map[string]string{"task_id": task.TaskID()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hostToolForTest(t, s, "pause_task").Call(context.Background(), input, nil); err != nil {
		t.Fatal(err)
	}
	if code, _, _, ok := agent.AbortReason(execCtx); !ok || code != "paused_by_orchestrator" {
		t.Fatalf("pause_task cancellation code=%q ok=%v, want paused_by_orchestrator", code, ok)
	}
}

// setAdmissionConcurrency configures the fixture without invoking settings HTTP effects.
func setAdmissionConcurrency(s *Server, enabled bool, limit int) error {
	settings := db.NewSettingsStoreWithDB(s.pg)
	if err := settings.SetSetting("task_concurrency_limit", strconv.Itoa(limit)); err != nil {
		return err
	}
	return settings.SetBool("task_concurrency_enabled", enabled)
}
