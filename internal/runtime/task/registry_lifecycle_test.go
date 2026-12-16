package task

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestCreationPublishesOnlyAfterCommit(t *testing.T) {
	r := &taskRegistry{}
	r.write(func(w registryWriter) { w.Put(fixtureHandle("1")); w.SetActive("1") })
	in := dto.TaskCreate{Description: "description", Goal: "goal", CompanyIDs: []int64{8}}
	failure := errors.New("insert failed")
	insertErr := failure
	commit := func() (dto.TaskInitialState, error) {
		require.False(t, r.state().companyMu.TryLock())
		require.Equal(t, "1", r.ActiveID())
		require.False(t, r.Exists("7"))
		return dto.TaskInitialState{Info: dto.TaskInfo{ID: "7", Description: in.Description, Goal: in.Goal, ParentRef: "1"}}, insertErr
	}
	r.execution = &execution{}
	_, err := r.CommitCreation(true, commit)
	require.ErrorIs(t, err, failure)
	require.False(t, r.Exists("7"))
	require.True(t, r.state().companyMu.TryLock())
	r.state().companyMu.Unlock()
	insertErr = nil
	created, err := r.CommitCreation(true, commit)
	require.NoError(t, err)
	require.Equal(t, "7", r.ActiveID())
	require.True(t, r.Exists("7"))
	require.Equal(t, "7", created.Info().ID)
	require.Equal(t, "1", created.Info().ParentRef)
	require.Equal(t, in.Description, created.Info().Description)
	require.True(t, r.state().companyMu.TryLock())
	r.state().companyMu.Unlock()
}

func TestCreatedTaskStaysBoundToOriginalInstance(t *testing.T) {
	restored := NewHandle(dto.TaskInfo{ID: "7", ExplorationID: 71}, LifecycleSnapshot{}, LLMState{}, nil)
	s, _, _ := admissionFixture(t)
	r := s.registry
	r.execution = &execution{Scheduler: s}
	created, err := r.CommitCreation(false, func() (dto.TaskInitialState, error) {
		return dto.TaskInitialState{Info: dto.TaskInfo{ID: "7", ExplorationID: 70}}, nil
	})
	require.NoError(t, err)
	require.True(t, s.BeginDelete("7"))
	_, ok := created.BeginOperation()
	require.False(t, ok)
	s.Runs.AbortDelete("7", false)
	release, ok := created.BeginOperation()
	require.True(t, ok)
	release()
	r.write(func(w registryWriter) { w.Put(restored) })
	_, ok = created.BeginOperation()
	require.False(t, ok)
	require.Zero(t, s.Runs.InflightCount("7"))
	require.EqualValues(t, 70, created.Snapshot().Info.ExplorationID)
	_, err = created.Admit("bootstrap")
	require.ErrorContains(t, err, "being deleted")
	require.Empty(t, restored.Wakeups())
}

func TestDeleteDrainAndStop(t *testing.T) {
	r := &taskRegistry{}
	r.write(func(w registryWriter) { w.Put(fixtureHandle("7")); w.Put(fixtureHandle("8")); w.SetActive("7") })
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()
	var events []string
	e := testEngine()
	e.resources.Runs.Registry = r
	startIdleTask(t, e.resources.Runs, r.exact("7"))
	e.chat = drainChat{
		cancel: func(id string, cause error) {
			require.Equal(t, "7", id)
			require.ErrorIs(t, cause, apperrors.AbortTaskDeleted)
			events = append(events, "cancel")
		},
		busy: func(string) bool { events = append(events, "wait"); return false },
	}
	e.drainSide = func(c context.Context, id string) error {
		events = append(events, "side")
		deadline, _ := c.Deadline()
		require.Equal(t, wantDeadline, deadline)
		return nil
	}
	e.evictAgents = func(id string) {
		require.False(t, r.Exists(id))
		require.Equal(t, "8", r.ActiveID())
		require.False(t, e.Started(id))
		events = append(events, "evict")
	}
	require.NoError(t, e.DrainTask(ctx, "7", "busy"))
	r.Forget("7", 7)
	require.True(t, e.Started("7"))
	e.StopTask("7")
	require.Equal(t, []string{"cancel", "wait", "side", "evict"}, events)
}

func TestTaskRestoreKeepsExistingHandlesAndSelection(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	registry := &taskRegistry{execution: &execution{Recovery: recovery}}
	first := NewHandle(dto.TaskInfo{ID: "1"}, LifecycleSnapshot{Name: "live"}, LLMState{}, nil)
	first.NotifyGoal([]string{"pending goal"})
	wakeups := first.Wakeups()
	registry.write(func(w registryWriter) { w.Put(first); w.SetActive("1") })
	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "1"}, Lifecycle: dto.TaskLifecycle{Name: "stale persisted value"}},
		{Info: dto.TaskInfo{ID: "2", CreatedAt: 100}, Lifecycle: dto.TaskLifecycle{Name: "newer"}},
	}, nil).Twice()
	loaded := registry.loadExisting()
	require.Len(t, loaded, 1)
	require.Equal(t, "2", loaded[0].TaskID())
	require.Same(t, first, registry.Resolve("active"))
	require.Equal(t, "live", registry.Resolve("1").SnapshotLifecycle().Name)
	require.Empty(t, registry.loadExisting())
	require.Same(t, loaded[0], registry.Resolve("2"))
	require.Equal(t, wakeups, first.Wakeups())
	require.Len(t, wakeups, 1)
	require.Equal(t, []dto.TaskTriggerEvent{{Kind: "goal", Goals: []string{"pending goal"}}}, first.DrainTriggers())
}

func TestTaskRestoreIsolatesExecution(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	registry := &taskRegistry{execution: &execution{Recovery: recovery}}
	initial := dto.TaskInitialState{Info: dto.TaskInfo{ID: "7", ExplorationID: 70}, Lifecycle: dto.TaskLifecycle{Status: "running", Paused: true}}
	old := registry.newHandle(initial)
	old.NotifyHint([]string{"old hint"})
	old.Hooks().PreToolUse(t.Context(), "Read", nil)
	registry.write(func(w registryWriter) { w.Put(old); w.SetActive("7") })
	registry.Forget("7", 7)

	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{initial}, nil).Once()
	loaded := registry.loadExisting()
	require.Len(t, loaded, 1)
	current := loaded[0]
	require.Same(t, current, registry.Resolve("active"))
	require.Equal(t, old.Info(), current.Info())
	require.NotSame(t, old, current)
	require.Empty(t, current.Wakeups())
	require.Empty(t, current.DrainTriggers())
	audit, ok := registry.AuditSnapshot("7")
	require.True(t, ok)
	require.Equal(t, dto.TaskAudit{Entries: []dto.TaskAuditEntry{}, Attributions: map[string]int{}}, audit)
	current.Hooks().PreToolUse(t.Context(), "Write", nil)
	audit, ok = registry.AuditSnapshot("7")
	require.True(t, ok)
	require.Len(t, audit.Entries, 1)
	require.Equal(t, "Write", audit.Entries[0].Tool)
	audit.Entries[0].Tool = "changed"
	audit.Attributions["changed"] = 1
	again, ok := current.AuditSnapshot()
	require.True(t, ok)
	require.Equal(t, "Write", again.Entries[0].Tool)
	require.Empty(t, again.Attributions)
	oldAudit, ok := old.AuditSnapshot()
	require.True(t, ok)
	require.Len(t, oldAudit.Entries, 1)
	require.Equal(t, "Read", oldAudit.Entries[0].Tool)
}

func TestLoadExistingPublishesOnlyAfterSuccessfulRead(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	registry := &taskRegistry{execution: &execution{Recovery: recovery}}
	rows := []dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "1", CreatedAt: 100}},
		{Info: dto.TaskInfo{ID: "2", CreatedAt: 200}},
	}
	recovery.EXPECT().ListTasks().Return(rows, errors.New("read failed")).Once()
	require.Empty(t, registry.loadExisting())
	require.Empty(t, registry.Ordered())
	require.Empty(t, registry.ActiveID())

	recovery.EXPECT().ListTasks().Run(func() {
		require.True(t, registry.state().mu.TryLock(), "task reads must run outside the membership lock")
		registry.state().mu.Unlock()
	}).Return(rows, nil).Once()
	require.Len(t, registry.loadExisting(), 2)
	require.Equal(t, "2", registry.ActiveID())
}

func TestStartupRestoresBarriersBeforeStartingAdmittedTasks(t *testing.T) {
	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	recovery := mockcomponent.NewMockTaskRecovery(t)
	intents := mockcomponent.NewMockTaskIntents(t)
	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "1", ExplorationID: 10, TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Status: "running"}},
		{Info: dto.TaskInfo{ID: "2", ExplorationID: 20, TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Status: "running", Paused: true}},
		{Info: dto.TaskInfo{ID: "3", ExplorationID: 30, TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Status: "running", Queued: true}},
		{Info: dto.TaskInfo{ID: "4", ExplorationID: 40}, Lifecycle: dto.TaskLifecycle{Status: "timeout"}},
		{Info: dto.TaskInfo{ID: "5", ExplorationID: 50}, Lifecycle: dto.TaskLifecycle{Status: "done"}},
	}, nil).Once()
	var events []string
	for id, exp := range []int64{10, 20, 30, 40} {
		intents.EXPECT().ResetRunningIntents(exp).Run(func(int64) {
			events = append(events, "reset "+strconv.Itoa(id+1))
		}).Return(1, nil).Once()
	}
	s, _, _ := admissionFixture(t)
	r := s.registry
	r.execution = &execution{Recovery: recovery, Scheduler: s}
	s.engine.appCtx = app
	s.engine.resources.Intents = intents
	for _, exp := range []int64{70, 20, 10} {
		intents.EXPECT().HasActiveIntent(exp).Run(func(int64) {
			require.True(t, s.engine.IsPaused("2"))
			for _, id := range []string{"1", "2", "3"} {
				require.True(t, s.Deadlines.Started(id))
			}
			events = append(events, "run "+strconv.Itoa(int(exp)))
		}).Return(true, nil).Once()
	}
	existing := NewHandle(fixtureHandle("5").Info(), LifecycleSnapshot{Status: "running"}, LLMState{}, nil)
	r.write(func(w registryWriter) { w.Put(existing); w.SetActive("5") })
	s.engine.restoreOnStartup(r)
	require.Equal(t, []string{"reset 1", "reset 2", "reset 3", "reset 4", "run 70", "run 20", "run 10"}, events)
	require.False(t, s.engine.Started("3"))
	require.False(t, s.engine.Started("4"))
	require.False(t, s.Deadlines.Started("4"))
	require.Same(t, existing, r.exact("5"))
}

func TestRestoreTaskAppliesBarrierOnlyToRequestedHandle(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "7", TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Paused: true, Status: "done"}},
		{Info: dto.TaskInfo{ID: "8", TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Paused: true, Status: "running"}},
	}, nil).Twice()
	recovery.EXPECT().ListTasks().Return(nil, errors.New("read failed")).Once()
	s, _, _ := admissionFixture(t)
	r := s.registry
	r.execution = &execution{Recovery: recovery, Scheduler: s}
	archive := archiveWorker{registry: r, scheduler: s}
	archive.LoadRestoredTask(7)
	require.True(t, s.engine.IsPaused("7"))
	require.False(t, s.engine.IsPaused("8"))
	require.False(t, s.Deadlines.Started("7"))
	require.False(t, s.Deadlines.Started("8"))
	before := r.exact("8")
	require.NotNil(t, before)
	archive.LoadRestoredTask(8)
	require.Same(t, before, r.exact("8"))
	require.True(t, s.engine.IsPaused("8"))
	require.True(t, s.Deadlines.Started("8"))
	archive.LoadRestoredTask(9)
	require.False(t, s.Deadlines.Started("9"))
	require.False(t, s.engine.IsPaused("9"))
}

func TestRestoreOnStartupRequiresExecutionBinding(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	require.ErrorContains(t, RestoreOnStartup(cfg), "not initialized")
	release, err := Bind(cfg, &taskRegistry{}, nil)
	require.NoError(t, err)
	defer release()
	require.ErrorIs(t, RestoreOnStartup(cfg), errExecutionUnavailable)
}

type controlHandle struct {
	fixtureHandle
	state     LifecycleSnapshot
	llm       LLMState
	cancelled []string
}

func (h *controlHandle) LifecycleState() LifecycleState                  { return controlState(h.state) }
func (h *controlHandle) updateLifecycle(update func(*LifecycleSnapshot)) { update(&h.state) }
func (h *controlHandle) TaskLLMState() LLMState                          { return h.llm }
func (h *controlHandle) SetTaskLLMState(state LLMState)                  { h.llm = state }
func (h *controlHandle) NotifyCancelled(iid int64, summary, reason string) {
	h.cancelled = append(h.cancelled, summary+"/"+reason)
}

func controlFixture(t *testing.T, task *controlHandle) (*scheduler, *engine, *int, *mockdb.MockTaskStore) {
	t.Helper()
	s, store, _ := admissionFixture(t, task)
	reconciled := 0
	s.requestReconcile = func(func()) { reconciled++ }
	s.registry.SelectActive(task.TaskID())
	return s, s.engine, &reconciled, store
}

func allowControl(LifecycleState) error { return nil }

func TestPauseTaskCommitsThenPublishesAndReconciles(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7", state: LifecycleSnapshot{Status: "running", Queued: true}}
	s, engine, reconciled, store := controlFixture(t, task)
	ctx := engine.resources.Runs.ExecContext(t.Context(), "7")
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", nil).Once()
	err := s.CommitPause("7", PauseByUser, allowControl)
	require.NoError(t, err)
	require.ErrorIs(t, context.Cause(ctx), agent.AbortPausedByUser)
	require.True(t, engine.IsPaused("7"))
	store.AssertNumberOfCalls(t, "ApplyTaskPause", 1)
	require.Equal(t, LifecycleState{Status: "running", Paused: true}, task.LifecycleState())
	require.Equal(t, 1, *reconciled)
}

func TestPauseTaskCompensatesWhenCommitFails(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	s, engine, reconciled, store := controlFixture(t, task)
	failure := errors.New("pause failed")
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", failure).Once()
	err := s.CommitPause("7", PauseByUser, allowControl)
	require.ErrorIs(t, err, failure)
	require.False(t, task.LifecycleState().Paused)
	require.False(t, engine.IsPaused("7"))
	require.Zero(t, *reconciled)
}

func TestPauseTaskKeepsExistingEnginePause(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	s, engine, _, store := controlFixture(t, task)
	engine.Pause("7", PauseByUser)
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", errors.New("pause failed")).Once()
	err := s.CommitPause("7", PauseByUser, allowControl)
	require.Error(t, err)
	require.True(t, engine.IsPaused("7"), "an already paused engine must not be resumed by compensation")
}

func TestControlValidationUnderAdmissionLock(t *testing.T) {
	h := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{Status: "done", Paused: true})
	s, _, _ := admissionFixture(t, h)
	r := s.registry
	engine := s.engine
	rejected := errors.New("rejected")
	validate := func(state LifecycleState) error {
		require.Equal(t, LifecycleState{Status: "done", Terminal: true, Paused: true}, state)
		require.False(t, r.state().admissionMu.TryLock())
		require.EqualValues(t, 1, s.Runs.InflightCount("7"))
		return rejected
	}
	require.ErrorIs(t, s.CommitPause("7", PauseByUser, validate), rejected)
	_, err := s.ResumePaused("7", validate)
	require.ErrorIs(t, err, rejected)
	require.False(t, engine.IsPaused("7"))
	require.Zero(t, s.Runs.InflightCount("7"))
}

func TestWorkerGatePreservesConflictOrder(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7", state: LifecycleSnapshot{Queued: true}}
	s, engine, _, _ := controlFixture(t, task)
	require.True(t, s.BeginDelete("7"))
	err := engine.WorkerGate("7")
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务正在删除，无法向 Worker 发送消息"), err)

	engine.resources.Runs.AbortDelete("7", false)
	err = engine.WorkerGate("7")
	require.Equal(t, apperrors.New(apperrors.Conflict, "排队中的任务无法向 Worker 发送消息"), err)

	engine.Pause("7", PauseByUser)
	err = engine.WorkerGate("7")
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务已暂停，请先恢复任务再向 Worker 发送消息"), err)
}

func TestWorkerGateRejectsSettling(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	_, engine, _, _ := controlFixture(t, task)
	engine.resources.Deadlines.markSettling("7")
	require.Equal(t, apperrors.New(apperrors.Conflict, "任务正在收尾，无法向 Worker 发送消息"), engine.WorkerGate("7"))
}

func TestLLMStatePublicationAndActivity(t *testing.T) {
	task := &controlHandle{fixtureHandle: "7"}
	s, engine, _, _ := controlFixture(t, task)
	registry := s.registry
	profile := int64(4)
	registry.CommitTaskLLMState("7", LLMState{ProfileIDs: []int64{4}, ActiveID: &profile})
	state, ok := registry.TaskLLMState("7")
	require.True(t, ok)
	require.Equal(t, []int64{4}, state.ProfileIDs)
	require.Equal(t, &profile, state.ActiveID)

	writer := mockcomponent.NewMockActivityWriter(t)
	engine.resources.Events.Writer = writer
	writer.EXPECT().Append(task.Info(), dto.ActivityEvent{Kind: "llm_switch"}).Return(1, nil).Once()
	out, err := engine.EmitTaskActivity("7", Activity{Kind: "llm_switch"})
	require.NoError(t, err)
	require.Equal(t, "llm_switch", out.Kind)
	_, err = engine.EmitTaskActivity("missing", Activity{})
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
}

func TestExecutionBindingRequiresControlResources(t *testing.T) {
	control := func() execution {
		s, _, _ := admissionFixture(t)
		return execution{Recovery: mockcomponent.NewMockTaskRecovery(t), Scheduler: s}
	}
	for _, tc := range []struct {
		name string
		edit func(*execution)
	}{
		{"recovery", func(e *execution) { e.Recovery = nil }},
		{"intents", func(e *execution) { e.Scheduler.engine.resources.Intents = nil }},
		{"engine", func(e *execution) { e.Scheduler.engine = nil }},
		{"scheduler", func(e *execution) { e.Scheduler = nil }},
		{"chat", func(e *execution) { e.Scheduler.engine.chat = nil }},
		{"context", func(e *execution) { e.Scheduler.engine.appCtx = nil }},
		{"side", func(e *execution) { e.Scheduler.engine.drainSide = nil }},
		{"eviction", func(e *execution) { e.Scheduler.engine.evictAgents = nil }},
		{"runs", func(e *execution) { e.Scheduler.engine.resources.Runs = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := control()
			tc.edit(&exec)
			_, err := bindExecution(&config.Config{RuntimeID: t.Name()}, &taskRegistry{}, exec)
			require.ErrorContains(t, err, "task execution resources are incomplete")
		})
	}
}

func TestRestoreAfterLLMProfileDelete(t *testing.T) {
	paused := NewHandle(dto.TaskInfo{ID: "7", ExplorationID: 70}, LifecycleSnapshot{Paused: true}, LLMState{}, nil)
	terminal := NewHandle(dto.TaskInfo{ID: "6", ExplorationID: 60}, LifecycleSnapshot{Status: "done"}, LLMState{}, nil)
	switched := newTestHandle(dto.TaskInfo{ID: "5", ExplorationID: 50})
	removed := newTestHandle(dto.TaskInfo{ID: "4"})
	missing := newTestHandle(dto.TaskInfo{ID: "3"})
	failed := newTestHandle(dto.TaskInfo{ID: "2"})
	running := newTestHandle(dto.TaskInfo{ID: "1", ExplorationID: 10})
	s, store, _ := admissionFixture(t, paused, terminal, switched, removed, missing, failed, running, fixtureHandle("invalid"))
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s.Nodes = nodes
	s.engine.agents = &agentCache{models: &testModels{global: testProvider{prov: &scriptedLLMProvider{}}}}
	r := s.registry.forBinding(s.engine, &execution{Scheduler: s})

	store.EXPECT().GetTask(int64(7)).Return(&db.Task{LLMChainRevision: 7}, nil).Once()
	nodes.EXPECT().ReopenIntentsByBlockedReason(int64(70), db.IntentBlockedLLMQuota).Run(func(int64, string) {
		require.EqualValues(t, 7, paused.TaskLLMState().ChainRevision)
		require.Empty(t, paused.Wakeups())
	}).Return(0, errors.New("best effort")).Once()
	store.EXPECT().GetTask(int64(6)).Return(&db.Task{LLMChainRevision: 6}, nil).Once()
	newer := LLMState{ChainRevision: 8, ProfileIDs: []int64{4}}
	store.EXPECT().GetTask(int64(5)).Run(func(int64) {
		// The concurrent switch exhausts the chain before the old row returns.
		require.True(t, r.CommitTaskLLMState("5", newer))
	}).Return(&db.Task{LLMChainRevision: 5}, nil).Once()
	store.EXPECT().GetTask(int64(4)).Run(func(int64) { r.Forget("4", 4) }).Return(&db.Task{LLMChainRevision: 4}, nil).Once()
	store.EXPECT().GetTask(int64(3)).Return(nil, nil).Once()
	store.EXPECT().GetTask(int64(2)).Return(nil, errors.New("read failed")).Once()
	store.EXPECT().GetTask(int64(1)).Return(&db.Task{LLMChainRevision: 1}, nil).Once()
	nodes.EXPECT().ReopenIntentsByBlockedReason(int64(10), db.IntentBlockedLLMQuota).Return(1, nil).Once()

	// A registry without an execution binding must not borrow this application's stores.
	s.registry.RestoreAfterLLMProfileDelete()
	require.Empty(t, paused.Wakeups())
	r.RestoreAfterLLMProfileDelete()
	require.True(t, paused.LifecycleState().Paused)
	require.EqualValues(t, 6, terminal.TaskLLMState().ChainRevision)
	require.Equal(t, newer, switched.TaskLLMState())
	require.False(t, r.Exists("4"))
	for _, h := range []Handle{paused, terminal, switched, running} {
		require.Len(t, h.Wakeups(), 1, h.TaskID())
	}
	for _, h := range []Handle{removed, missing, failed} {
		require.Empty(t, h.Wakeups(), h.TaskID())
	}
}

func TestOrchestratorPauseCancelsChatOnlyAfterCommit(t *testing.T) {
	h := &controlHandle{fixtureHandle: "7", state: LifecycleSnapshot{Status: "running"}}
	s, engine, reconciled, store := controlFixture(t, h)
	var causes []error
	engine.chat = drainChat{cancel: func(id string, cause error) {
		require.Equal(t, "7", id)
		require.True(t, h.LifecycleState().Paused)
		causes = append(causes, cause)
	}}
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", errors.New("pause failed")).Once()
	ctx := engine.resources.Runs.ExecContext(t.Context(), "7")
	err := s.CommitPause("7", PauseByOrchestrator, allowControl)
	require.Error(t, err)
	require.Empty(t, causes)
	require.ErrorIs(t, context.Cause(ctx), agent.AbortPausedByOrchestrator)
	ctx = engine.resources.Runs.ExecContext(t.Context(), "7")
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", nil).Once()
	err = s.CommitPause("7", PauseByOrchestrator, allowControl)
	require.NoError(t, err)
	require.ErrorIs(t, context.Cause(ctx), agent.AbortPausedByOrchestrator)
	require.Equal(t, []error{apperrors.AbortChatPausedWithTask}, causes)
	require.Equal(t, 1, *reconciled)
}

type drainChat struct {
	Chat
	cancel func(string, error)
	busy   func(string) bool
}

func (c drainChat) Cancel(id string, cause error) bool {
	if c.cancel == nil {
		return false
	}
	c.cancel(id, cause)
	return true
}
func (c drainChat) Busy(id string) bool { return c.busy(id) }

func TestDrainWaitsForChatAndOperationsWithinSharedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		e := testEngine()
		runs := e.resources.Runs
		require.True(t, runs.BeginTaskOperation("7"))
		var busy atomic.Bool
		busy.Store(true)
		var cancelled error
		var deadline time.Time
		e.chat = drainChat{
			cancel: func(id string, cause error) { cancelled = cause },
			busy:   func(string) bool { return busy.Load() },
		}
		e.drainSide = func(ctx context.Context, id string) error { deadline, _ = ctx.Deadline(); return nil }
		done := make(chan error, 1)
		go func() { done <- e.DrainTask(t.Context(), "7", "busy") }()
		synctest.Wait()
		require.ErrorIs(t, cancelled, apperrors.AbortTaskDeleted)
		require.Empty(t, done)
		runs.EndTaskOperation("7")
		time.Sleep(time.Second)
		synctest.Wait()
		require.Empty(t, done)
		busy.Store(false)
		time.Sleep(20 * time.Millisecond)
		synctest.Wait()
		require.NoError(t, <-done)
		require.Equal(t, start.Add(10*time.Second), deadline)
	})
}

func TestDrainWaitHonorsContextWhileOperationsRemain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := testEngine()
		runs := e.resources.Runs
		require.True(t, runs.BeginTaskOperation("9"))
		defer runs.EndTaskOperation("9")
		e.chat = drainChat{busy: func(string) bool { return false }}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		require.EqualError(t, e.DrainTask(ctx, "9", "busy"), "busy")
		require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	})
}
