package task

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func admissionTask(info dto.TaskInfo, state LifecycleSnapshot) taskstate.Handle {
	return taskstate.NewHandle(info, state, LLMState{}, nil)
}

func admissionFixture(t *testing.T, tasks ...taskstate.Handle) (*scheduler, *mockdb.MockTaskStore, *mockdb.MockSettingsStore) {
	t.Helper()
	store := mockdb.NewMockTaskStore(t)
	settings := mockdb.NewMockSettingsStore(t)
	e := testEngine()
	e.appCtx = t.Context()
	e.chat = drainChat{}
	e.settings = settings
	e.planner.Store = store
	e.resources.Deadlines.Store = store
	// Admission tests start real loops. Keep the single worker idle.
	settings.EXPECT().GetSetting("workers").Return("1", true, nil).Maybe()
	nodes := mockdb.NewMockExplorationNodeStore(t)
	nodes.EXPECT().Frontier(mock.Anything, 20).Return(nil, nil).Maybe()
	e.resources.Nodes = nodes
	runs := e.resources.Runs
	runs.Index.Write(func(w taskstate.Writer) {
		for _, task := range tasks {
			w.Put(task)
		}
	})
	runs.Users = lifecycle.New()
	t.Cleanup(func() { runs.Users.Cancel(context.Canceled); runs.Users.Wait() })
	return &scheduler{
		Runs: runs, engine: e,
		Store: store, Settings: settings, Nodes: nodes, Edges: mockdb.NewMockExplorationEdgeStore(t),
		Events: e.resources.Events, Deadlines: e.resources.Deadlines,
	}, store, settings
}

func expectSingleSlot(settings *mockdb.MockSettingsStore, reads int) {
	settings.EXPECT().GetSetting("task_concurrency_enabled").Return("true", true, nil).Times(reads)
	settings.EXPECT().GetSetting("task_concurrency_limit").Return("1", true, nil).Times(reads)
}

func TestSchedulerReadsCurrentWorkerCount(t *testing.T) {
	settings := mockdb.NewMockSettingsStore(t)
	s := &scheduler{Settings: settings}
	settings.EXPECT().GetSetting("workers").Return(" 7 ", true, nil).Once()
	require.Equal(t, 7, s.WorkerCount())
	settings.EXPECT().GetSetting("workers").Return("", false, errors.New("unavailable")).Once()
	require.Equal(t, 3, s.WorkerCount())
}

func readyForAdmission(taskstate.Handle) (*agent.Planner, *agent.Worker) {
	return &agent.Planner{}, &agent.Worker{}
}

func TestSchedulerRequiresExactTaskID(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{Paused: true})
	s, _, _ := admissionFixture(t, task)
	require.True(t, s.Runs.Index.SelectActive("7"))
	for _, id := range []string{"", "active", "007", "missing"} {
		require.EqualError(t, s.CommitPause(id, PauseByUser), "task not found")
		_, err := s.Admit(id, "resume")
		require.EqualError(t, err, "task not found")
		_, err = s.ResumePaused(id)
		require.EqualError(t, err, "task not found")
	}
	require.True(t, task.LifecycleState().Paused)
}

func TestSchedulerReconcileDefersPassToApplication(t *testing.T) {
	s, _, settings := admissionFixture(t)
	var pass func()
	s.requestReconcile = func(run func()) { pass = run }
	s.Reconcile()
	require.NotNil(t, pass)
	settings.EXPECT().GetSetting("task_concurrency_enabled").Return("false", true, nil).Once()
	pass()
}

// Keep admission tests on the already-started path without starting agents.
func startIdleTask(t *testing.T, e *runState, task taskstate.Handle) {
	t.Helper()
	require.True(t, e.StartLoops(t.Context(), task, nil, func(ctx context.Context) { <-ctx.Done() }))
	t.Cleanup(func() { e.StopTask(task.TaskID(), nil) })
}

// Change state immediately after the candidate snapshot, as a deadline
// coordinator can do without holding the scheduler's admission lock.
type changingQueuedTask struct {
	taskstate.Handle
	afterSnapshot func()
}

func (h *changingQueuedTask) SnapshotLifecycle() LifecycleSnapshot {
	snapshot := h.Handle.SnapshotLifecycle()
	if change := h.afterSnapshot; change != nil {
		h.afterSnapshot = nil
		change()
	}
	return snapshot
}

func TestReconcileRechecksQueuedTaskBeforePromotion(t *testing.T) {
	for _, status := range []string{"timeout", "done", "failed"} {
		t.Run(status, func(t *testing.T) {
			task := &changingQueuedTask{Handle: admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{
				Status: "running", Queued: true, QueueMode: "resume",
			})}
			task.afterSnapshot = func() {
				task.UpdateLifecycle(func(state *LifecycleSnapshot) { state.Status = status })
			}
			s, _, settings := admissionFixture(t, task)
			settings.EXPECT().GetSetting("task_concurrency_enabled").Return("false", true, nil).Once()
			s.ReconcileNow()
			require.Equal(t, status, task.LifecycleState().Status)
			require.True(t, task.LifecycleState().Queued)
			require.Empty(t, task.Wakeups())
			require.False(t, s.Runs.Started("7"))
			require.Zero(t, s.Runs.InflightCount("7"))
		})
	}
}

// Only one slot remains. An unavailable model and a lost status comparison
// must both leave it available for the oldest remaining ready task.
func TestReconcileSkipsUnavailableAndConflictedEntries(t *testing.T) {
	var tasks []taskstate.Handle
	for i, id := range []string{"7", "2", "10", "1"} {
		tasks = append(tasks, admissionTask(dto.TaskInfo{ID: id}, LifecycleSnapshot{
			Queued: true, QueuedAt: int64(i + 1), QueueMode: "resume", Status: "running",
		}))
	}
	s, store, settings := admissionFixture(t, tasks...)
	expectSingleSlot(settings, 1)
	s.engine.resources.Resolve = func(h taskstate.Handle) (*agent.Planner, *agent.Worker) {
		if h.TaskID() == "7" {
			return nil, nil
		}
		return readyForAdmission(h)
	}
	for _, task := range tasks {
		s.Runs.Pause(task.TaskID(), context.Canceled)
		startIdleTask(t, s.Runs, task)
	}
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(int64(2), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, sql.ErrNoRows).Once(),
		store.EXPECT().ApplyTaskAdmission(int64(10), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once(),
	)
	s.ReconcileNow()
	for _, task := range tasks {
		id := task.TaskID()
		promoted := id == "10"
		require.Equal(t, !promoted, task.LifecycleState().Queued, id)
		require.Equal(t, !promoted, s.Runs.IsPaused(id), id)
		require.Equal(t, promoted, len(task.Wakeups()) > 0, id)
		require.Zero(t, s.Runs.InflightCount(id), id)
	}
}

func TestConcurrentResumesOfSameTaskCommitOnce(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{
		Paused: true, Status: "running", FirstRunAt: 1,
	})
	s, store, settings := admissionFixture(t, task)
	s.engine.resources.Resolve = readyForAdmission
	startIdleTask(t, s.Runs, task)
	s.Runs.Pause("7", context.Canceled)
	settings.EXPECT().GetSetting("task_concurrency_enabled").Return("false", true, nil).Once()
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "running").
		Return(db.TaskAdmissionState{}, nil).Once()

	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := range results {
		wg.Go(func() {
			<-start
			_, results[i] = s.ResumePaused("7")
		})
	}
	close(start)
	wg.Wait()
	require.ElementsMatch(t, []error{nil, ErrTaskNotPaused}, results)
	require.False(t, task.LifecycleState().Paused)
	require.False(t, s.Runs.IsPaused("7"))
	require.Zero(t, s.Runs.InflightCount("7"))
}

func TestConcurrentResumesShareOneSlot(t *testing.T) {
	var tasks []taskstate.Handle
	for _, id := range []string{"1", "2"} {
		tasks = append(tasks, admissionTask(dto.TaskInfo{ID: id}, LifecycleSnapshot{
			Paused: true, Status: "running", FirstRunAt: 1,
		}))
	}
	s, store, settings := admissionFixture(t, tasks...)
	expectSingleSlot(settings, 2)
	s.engine.resources.Resolve = readyForAdmission
	for _, task := range tasks {
		startIdleTask(t, s.Runs, task)
		s.Runs.Pause(task.TaskID(), context.Canceled)
	}
	at := time.Unix(20, 1)
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(mock.Anything, "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once(),
		store.EXPECT().ApplyTaskAdmission(mock.Anything, "running", true, "resume", false, "running").Return(db.TaskAdmissionState{QueuedAt: &at, QueueMode: "resume"}, nil).Once(),
	)
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.Events.Activities = activity
	activity.EXPECT().AppendActivity(mock.Anything, db.Activity{
		Worker: "system", Kind: "text", Summary: "已排队：达到并发上限 1，等待空位后自动开始",
	}).Return(1, nil).Once()

	start := make(chan struct{})
	var wg sync.WaitGroup
	var queued [2]bool
	var errs [2]error
	for i, task := range tasks {
		wg.Go(func() {
			<-start
			queued[i], errs[i] = s.ResumePaused(task.TaskID())
		})
	}
	close(start)
	wg.Wait()
	require.NotEqual(t, queued[0], queued[1])
	for i, task := range tasks {
		require.NoError(t, errs[i])
		require.Equal(t, queued[i], task.LifecycleState().Queued)
		require.False(t, task.LifecycleState().Paused)
		require.Equal(t, queued[i], s.Runs.IsPaused(task.TaskID()))
		require.Zero(t, s.Runs.InflightCount(task.TaskID()))
	}
	require.Equal(t, 1, s.runningTaskCount(""))
}

func TestAdmissionFailureRestoresOnlyNewBarrier(t *testing.T) {
	failure := errors.New("admission failed")
	for _, tc := range []struct {
		name  string
		state LifecycleSnapshot
		held  bool
		mode  string
	}{
		{"new hold", LifecycleSnapshot{Status: "running"}, false, "resume"},
		{"paused", LifecycleSnapshot{Status: "running", Paused: true}, true, "resume"},
		{"bootstrap requeued", LifecycleSnapshot{Status: "running", Queued: true, QueueMode: "bootstrap", QueuedAt: 123}, true, "bootstrap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := admissionTask(dto.TaskInfo{ID: "7"}, tc.state)
			s, store, settings := admissionFixture(t, task)
			expectSingleSlot(settings, 1)
			if tc.held {
				s.Runs.Pause("7", context.Canceled)
			}
			store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, tc.mode, tc.state.Queued, "running").
				Run(func(int64, string, bool, string, bool, string) {
					require.True(t, s.Runs.IsPaused("7"))
					require.Equal(t, tc.state, task.SnapshotLifecycle())
				}).Return(db.TaskAdmissionState{}, failure).Once()
			_, err := s.Admit(task.TaskID(), "resume")
			require.ErrorIs(t, err, failure)
			require.Equal(t, tc.state, task.SnapshotLifecycle())
			require.Equal(t, tc.held, s.Runs.IsPaused("7"))
			require.Zero(t, s.Runs.InflightCount("7"))
		})
	}
}

func TestReconcileUnavailableModelWaitsForCallsAndCompensatesOnFailure(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{Status: "running", FirstRunAt: 1})
	s, store, settings := admissionFixture(t, task)
	expectSingleSlot(settings, 2)
	s.Runs.BeginLLMCall("7")
	s.ReconcileNow()
	require.False(t, s.Runs.IsPaused("7"))
	require.Equal(t, 1, s.runningTaskCount(""))
	s.Runs.EndLLMCall("7")
	store.EXPECT().EnqueueTask(int64(7), "resume").Run(func(int64, string) {
		require.True(t, s.Runs.IsPaused("7"))
	}).Return(time.Time{}, "", errors.New("queue failed")).Once()
	s.ReconcileNow()
	require.False(t, task.LifecycleState().Queued)
	require.False(t, s.Runs.IsPaused("7"))
	require.Len(t, task.Wakeups(), 1)
}

func TestReconcileParksAndPromotesWhenModelRecovers(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7", ExplorationID: 70}, LifecycleSnapshot{Status: "running", FirstRunAt: 1})
	s, store, settings := admissionFixture(t, task)
	startIdleTask(t, s.Runs, task)
	expectSingleSlot(settings, 2)
	at := time.Unix(20, 1)
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.Events.Activities = activity
	mock.InOrder(
		store.EXPECT().EnqueueTask(int64(7), "resume").Return(at, "resume", nil).Once(),
		activity.EXPECT().AppendActivity(task.Info().ExplorationID, db.Activity{
			Worker: "system", Kind: "text", Summary: "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始",
		}).Return(1, nil).Once(),
	)
	s.ReconcileNow()
	parked := task.SnapshotLifecycle()
	require.True(t, parked.Queued)
	require.Equal(t, at.UnixNano(), parked.QueuedAt)
	require.Equal(t, "resume", parked.QueueMode)
	require.True(t, s.Runs.IsPaused("7"))
	require.Empty(t, task.Wakeups())

	s.engine.resources.Resolve = readyForAdmission
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once()
	s.ReconcileNow()
	require.False(t, task.LifecycleState().Queued)
	require.Zero(t, task.SnapshotLifecycle().QueuedAt)
	require.False(t, s.Runs.IsPaused("7"))
	require.Len(t, task.Wakeups(), 1)
}

func TestAdmissionRejectsStaleHandleAfterRestore(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	old, current := admissionTask(info, LifecycleSnapshot{}), admissionTask(info, LifecycleSnapshot{})
	s, _, _ := admissionFixture(t, current)
	_, err := s.admit(old, "resume", false)
	require.ErrorContains(t, err, "being deleted")
	require.Empty(t, current.Wakeups())
	require.Zero(t, s.Runs.InflightCount(info.ID))
}

func TestBeginTaskDeleteSerializesWithLifecycleLock(t *testing.T) {
	s, _, _ := admissionFixture(t)
	unlock := s.Runs.Index.LockAdmission()
	done := make(chan bool, 1)
	go func() { done <- s.BeginDelete("42") }()

	select {
	case <-done:
		t.Fatal("delete barrier bypassed the lifecycle lock")
	case <-time.After(20 * time.Millisecond):
	}
	if s.Runs.IsDeleting("42") {
		t.Fatal("delete barrier was installed before the admission lock was released")
	}
	unlock()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("delete barrier was not installed after lifecycle lock release")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for delete barrier")
	}
	s.Runs.AbortDelete("42", false)
}

func TestDeletingRunningTaskKeepsConcurrencySlotUntilCommit(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "42"}, LifecycleSnapshot{Status: "running"})
	s, _, _ := admissionFixture(t, task)
	if !s.BeginDelete(task.TaskID()) {
		t.Fatal("install delete barrier")
	}
	if !s.occupiesConcurrencySlot(task) {
		t.Fatal("temporary delete pause released the running task's slot before commit")
	}
	s.Runs.AbortDelete(task.TaskID(), false)
}

func TestTaskAdmissionRechecksDeleteBarrierAfterAdmissionLock(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "42"}, LifecycleSnapshot{})
	s, _, _ := admissionFixture(t, task)

	unlock := s.Runs.Index.LockAdmission()
	started := make(chan struct{})
	admitDone := make(chan error, 1)
	go func() {
		close(started)
		_, err := s.Admit(task.TaskID(), "resume")
		admitDone <- err
	}()
	<-started
	if !s.Runs.BeginDelete(task.TaskID()) {
		t.Fatal("install delete barrier")
	}
	unlock()
	require.ErrorContains(t, <-admitDone, "being deleted")
	s.Runs.AbortDelete(task.TaskID(), false)
}

func TestTimeoutRevivalWaitsBehindReadyBacklog(t *testing.T) {
	older := admissionTask(dto.TaskInfo{ID: "1"}, LifecycleSnapshot{
		Status: "running", Queued: true, QueuedAt: 1, QueueMode: "resume",
	})
	task := admissionTask(dto.TaskInfo{ID: "7", TimeoutSeconds: 60}, LifecycleSnapshot{
		Status: "timeout", FirstRunAt: 10, DeadlineAt: 70,
	})
	s, store, settings := admissionFixture(t, older, task)
	s.engine.resources.Resolve = readyForAdmission
	nodes := s.engine.resources.Nodes.(*mockdb.MockExplorationNodeStore)
	nodes.EXPECT().HasActiveIntent(int64(0)).Return(true, nil).Once()
	s.Deadlines.markSettling("7")
	require.EqualValues(t, 70, s.Deadlines.Deadline(task))
	expectSingleSlot(settings, 2)
	at := time.Unix(80, 1)
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.Events.Activities = activity
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, "resume", false, "timeout").
			Run(func(int64, string, bool, string, bool, string) {
				require.True(t, s.Deadlines.IsSettling("7"))
				require.True(t, s.Runs.IsPaused("7"))
				require.Equal(t, "timeout", task.LifecycleState().Status)
			}).Return(db.TaskAdmissionState{QueuedAt: &at, QueueMode: "resume"}, nil).Once(),
		activity.EXPECT().AppendActivity(task.Info().ExplorationID, db.Activity{
			Worker: "system", Kind: "text", Summary: "已排队：已有更早的任务等待运行，将按 FIFO 顺序自动开始",
		}).Return(1, nil).Once(),
		store.EXPECT().ApplyTaskAdmission(int64(1), "running", false, "", false, "running").
			Return(db.TaskAdmissionState{}, nil).Once(),
	)
	queued, err := s.Admit(task.TaskID(), "resume")
	require.NoError(t, err)
	require.True(t, queued)
	require.False(t, s.Deadlines.IsSettling("7"))
	require.Zero(t, s.Deadlines.Deadline(task))
	require.Equal(t, LifecycleSnapshot{Status: "running", Queued: true, QueueMode: "resume", QueuedAt: at.UnixNano()}, task.SnapshotLifecycle())
	s.ReconcileNow()
	require.True(t, s.Runs.Started("1"))
	require.False(t, s.Runs.Started("7"))
	require.True(t, s.Runs.IsPaused("7"))
}

func TestAbortDeleteRestoresCommittedBarrier(t *testing.T) {
	for _, tc := range []struct {
		name       string
		row        *db.Task
		err        error
		wantPaused bool
	}{
		{"persisted running", &db.Task{}, nil, false},
		{"persisted queued", &db.Task{Queued: true}, nil, true},
		{"read failure uses live pause", nil, errors.New("read failed"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{Paused: true})
			s, store, _ := admissionFixture(t, task)
			require.True(t, s.BeginDelete("7"))
			require.False(t, s.BeginDelete("7"))
			store.EXPECT().GetTask(int64(7)).Run(func(int64) {
				requireLockHeld(t, s.Runs.Index.LockAdmission)
				require.True(t, s.Runs.IsDeleting("7"))
			}).Return(tc.row, tc.err).Once()
			s.AbortDelete("7")
			require.False(t, s.Runs.IsDeleting("7"))
			require.Equal(t, tc.wantPaused, s.Runs.IsPaused("7"))
			require.Equal(t, !tc.wantPaused, len(task.Wakeups()) > 0)
		})
	}
}

func TestAdmissionDecisions(t *testing.T) {
	running := LifecycleSnapshot{Status: "running"}
	for _, tc := range []struct {
		name  string
		state admissionState
		want  admissionDecision
	}{
		{
			"free slot",
			admissionState{Lifecycle: running, Limited: true, Limit: 2, Running: 1, Ready: true},
			admissionDecision{Status: "running", ResumeOnFailure: true},
		},
		{
			"last slot occupied",
			admissionState{Lifecycle: running, Limited: true, Limit: 2, Running: 2, Ready: true},
			admissionDecision{Status: "running", Reason: atCapacity, Pause: true, ResumeOnFailure: true},
		},
		{
			"backlog precedes capacity",
			admissionState{Lifecycle: running, Limited: true, Limit: 1, Running: 2, Ready: true, ReadyBacklog: true},
			admissionDecision{Status: "running", Reason: readyBacklog, Pause: true, ResumeOnFailure: true},
		},
		{
			"missing model precedes backlog",
			admissionState{Lifecycle: running, Limited: true, Limit: 1, Started: true, ReadyBacklog: true},
			admissionDecision{Status: "running", Reason: modelUnavailable, Pause: true, ResumeOnFailure: true},
		},
		{
			"running task keeps its slot when limit falls",
			admissionState{Lifecycle: running, Limited: true, Limit: 1, Running: 2, Started: true, Ready: true, ReadyBacklog: true},
			admissionDecision{Status: "running"},
		},
		{
			"unlimited does not wait for a model",
			admissionState{Lifecycle: running, ReadyBacklog: true},
			admissionDecision{Status: "running", ResumeOnFailure: true},
		},
		{
			"revival changes terminal status",
			admissionState{Lifecycle: LifecycleSnapshot{Status: "timeout"}, Started: true},
			admissionDecision{Status: "running", Pause: true, ResumeOnFailure: true},
		},
		{
			"existing engine barrier survives failure",
			admissionState{Lifecycle: running, Started: true, EnginePaused: true},
			admissionDecision{Status: "running", Pause: true},
		},
		{
			"queued loops require admission",
			admissionState{Lifecycle: LifecycleSnapshot{Status: "running", Queued: true}, Started: true, Limited: true, Ready: true, Limit: 1, Running: 1},
			admissionDecision{Status: "running", Reason: atCapacity, Pause: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.state.Decide())
		})
	}
}

func TestPromotionCandidatesUseNanosecondsAndLegacyCreationTime(t *testing.T) {
	at := int64(30 * time.Second)
	queued := func(id string, stamp int64) taskstate.Handle {
		return taskstate.NewHandle(dto.TaskInfo{ID: id, CreatedAt: 30}, LifecycleSnapshot{Queued: true, QueuedAt: stamp}, LLMState{}, nil)
	}
	first, second := queued("20", at-1), queued("2", 0)
	third, last := queued("10", at), queued("1", at+1)
	s, _, _ := admissionFixture(t, last, third, second, first,
		admissionTask(dto.TaskInfo{ID: "3"}, LifecycleSnapshot{}),
		admissionTask(dto.TaskInfo{ID: "4"}, LifecycleSnapshot{Queued: true, Paused: true}),
		admissionTask(dto.TaskInfo{ID: "5"}, LifecycleSnapshot{Queued: true, Status: "done"}),
	)
	require.Equal(t, []taskstate.Handle{first, second, third, last}, s.promotionCandidates())
}

func TestResumeAdmissionMode(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s := &scheduler{Nodes: nodes}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	require.Equal(t, "resume", s.resumeAdmissionMode(nil))
	require.Equal(t, "bootstrap", s.resumeAdmissionMode(admissionTask(info, LifecycleSnapshot{QueueMode: "bootstrap"})))
	require.Equal(t, "resume", s.resumeAdmissionMode(admissionTask(info, LifecycleSnapshot{FirstRunAt: 10})))

	legacy := admissionTask(info, LifecycleSnapshot{Queued: true})
	nodes.EXPECT().ListByKind(info.ExplorationID, db.KindGoal, 1).Return(nil, nil).Once()
	require.Equal(t, "bootstrap", s.resumeAdmissionMode(legacy))
	nodes.EXPECT().ListByKind(info.ExplorationID, db.KindGoal, 1).Return([]*db.Node{{ID: 12}}, nil).Once()
	require.Equal(t, "resume", s.resumeAdmissionMode(legacy))
	nodes.EXPECT().ListByKind(info.ExplorationID, db.KindGoal, 1).Return(nil, errors.New("read failed")).Once()
	require.Equal(t, "resume", s.resumeAdmissionMode(legacy))
}

func TestBootstrapSkipsMissingOrPausedTask(t *testing.T) {
	s, _, _ := admissionFixture(t)
	s.bootstrapTask(nil)
	s.Runs.Pause("7", context.Canceled)
	s.bootstrapTask(admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{}))
	require.False(t, s.Runs.Started("7"))
}

func TestBootstrapStopsWhenDeletedDuringInitialization(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	s, _, _ := admissionFixture(t)
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.Events.Activities = activity
	activity.EXPECT().AppendActivity(info.ExplorationID, db.Activity{
		Worker: "planner", Kind: "round", Summary: "第 0 轮目标拆解",
	}).Return(1, nil).Once()
	s.decompose = func(ctx context.Context, got dto.TaskInfo) []dto.GoalInput {
		require.Equal(t, info, got)
		require.NoError(t, ctx.Err())
		require.True(t, s.BeginDelete(info.ID))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.NoError(t, s.engine.appCtx.Err())
		return []dto.GoalInput{{Text: "discarded"}}
	}

	s.bootstrapTask(admissionTask(info, LifecycleSnapshot{}))
	require.False(t, s.Runs.Started(info.ID))
}

func TestBootstrapPublishesSummariesBeforeWakingPlanner(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	task := admissionTask(info, LifecycleSnapshot{})
	s, _, _ := admissionFixture(t)
	// Use the already-running path so Run only wakes the task.
	startIdleTask(t, s.Runs, task)
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.Events.Activities = activity
	expect := func(kind, summary string) *mock.Call {
		return activity.EXPECT().AppendActivity(info.ExplorationID, db.Activity{
			Worker: "planner", Kind: kind, Summary: summary,
		}).Run(func(int64, db.Activity) {
			require.Empty(t, task.Wakeups())
		}).Return(1, nil).Once()
	}
	inputs := []dto.GoalInput{{Text: "first"}, {Text: "second", VulnClass: "class"}}
	s.decompose = func(ctx context.Context, got dto.TaskInfo) []dto.GoalInput {
		require.Same(t, s.Runs.ExecContext(s.engine.appCtx, info.ID), ctx)
		require.Equal(t, info, got)
		return inputs
	}
	mock.InOrder(
		expect("round", "第 0 轮目标拆解"),
		expect("text", "first"),
		expect("text", "[class] second"),
	)
	s.bootstrapTask(task)
	require.Len(t, task.Wakeups(), 1)
}

func TestBootstrapAdmissionClearsQueuedPauseBarrier(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{})
	s, _, _ := admissionFixture(t, task)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.engine.appCtx = ctx
	s.Runs.Pause(task.TaskID(), context.Canceled)
	s.startAdmittedTask(task, "bootstrap")
	s.Runs.Users.Wait()
	require.False(t, s.Runs.IsPaused(task.TaskID()))
	require.Zero(t, s.Runs.InflightCount(task.TaskID()))
}

func TestPromotedBootstrapHoldsOperationUntilInitializationStops(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	task := admissionTask(info, LifecycleSnapshot{Status: "running", Queued: true, QueueMode: "bootstrap"})
	s, store, settings := admissionFixture(t, task)
	s.Runs.Pause("7", context.Canceled)
	settings.EXPECT().GetSetting("task_concurrency_enabled").Return("false", true, nil).Once()
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.Events.Activities = activity
	entered := make(chan context.Context, 1)
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "running").
			Return(db.TaskAdmissionState{}, nil).Once(),
		activity.EXPECT().AppendActivity(info.ExplorationID, db.Activity{Worker: "planner", Kind: "round", Summary: "第 0 轮目标拆解"}).Return(1, nil).Once(),
	)
	s.decompose = func(ctx context.Context, _ dto.TaskInfo) []dto.GoalInput {
		entered <- ctx
		<-ctx.Done()
		return []dto.GoalInput{{Text: "discarded"}}
	}
	s.ReconcileNow()
	defer s.Runs.CancelExec("7", context.Canceled)
	select {
	case ctx := <-entered:
		require.NoError(t, ctx.Err())
		require.False(t, task.LifecycleState().Queued)
		require.False(t, s.Runs.IsPaused("7"))
		require.EqualValues(t, 1, s.Runs.InflightCount("7"))
		require.True(t, s.BeginDelete("7"))
		require.ErrorIs(t, ctx.Err(), context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("bootstrap did not start after promotion")
	}
	s.Runs.Users.Wait()
	require.Zero(t, s.Runs.InflightCount("7"))
	require.False(t, s.Runs.Started("7"))
}

func TestPauseRespectsDeleteBarrier(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{Status: "running"})
	s, _, _ := admissionFixture(t, task)
	require.True(t, s.BeginDelete("7"))
	err := s.CommitPause("7", PauseByUser)
	require.EqualError(t, err, "任务正在删除，无法控制")
	require.True(t, s.engine.IsDeleting("7"))
	require.Zero(t, s.Runs.InflightCount("7"))
	require.False(t, task.LifecycleState().Paused)
}
