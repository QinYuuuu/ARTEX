package task

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func admissionTask(info dto.TaskInfo, state LifecycleSnapshot) Handle {
	return NewHandle(info, state, LLMState{}, nil)
}

func admissionFixture(t *testing.T, tasks ...Handle) (*scheduler, *mockdb.MockTaskStore, *mockcomponent.MockSettings) {
	t.Helper()
	store := mockdb.NewMockTaskStore(t)
	settings := mockcomponent.NewMockSettings(t)
	runs := newRuns()
	runs.Registry = &taskRegistry{}
	runs.Registry.Write(func(w Writer) {
		for _, task := range tasks {
			w.Put(task)
		}
	})
	runs.Users = &lifecycle.Group{}
	t.Cleanup(func() { runs.Users.Cancel(context.Canceled); runs.Users.Wait() })
	return &scheduler{
		Context: t.Context(), Runs: runs, Store: store, Settings: settings,
		engine: &controlEngine{lifecycleRunner: lifecycleRunner{
			begin:    runs.BeginOperation,
			deadline: func(context.Context, Handle) {},
			run:      func(ctx context.Context, h Handle) { runs.StartLoops(ctx, h, nil) },
		}},
		Events:    &explorationruntime.Publisher{},
		Deadlines: &deadlines{Runs: runs, Store: store},
	}, store, settings
}

func readyForAdmission(Handle) bool { return true }

// Keep admission tests on the already-started path without starting agents.
func startIdleTask(t *testing.T, e *runState, task Handle) {
	t.Helper()
	require.True(t, e.StartLoops(t.Context(), task, nil, func(ctx context.Context) { <-ctx.Done() }))
	t.Cleanup(func() { e.StopTask(task.TaskID(), nil) })
}

// Change state immediately after the candidate snapshot, as a deadline
// coordinator can do without holding the scheduler's admission lock.
type changingQueuedTask struct {
	Handle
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
				state := task.Lifecycle()
				state.Status = status
				task.ApplyLifecycle(state)
			}
			s, _, settings := admissionFixture(t, task)
			settings.EXPECT().ConcurrencyLimit().Return(false, 0).Once()
			s.Reconcile()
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
	var tasks []Handle
	for i, id := range []string{"7", "2", "10", "1"} {
		tasks = append(tasks, admissionTask(dto.TaskInfo{ID: id}, LifecycleSnapshot{
			Queued: true, QueuedAt: int64(i + 1), QueueMode: "resume", Status: "running",
		}))
	}
	s, store, settings := admissionFixture(t, tasks...)
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Once()
	s.engine.(*controlEngine).readyFor = func(h Handle) bool { return h.TaskID() != "7" }
	for _, task := range tasks {
		s.Runs.Pause(task.TaskID(), context.Canceled)
		startIdleTask(t, s.Runs, task)
	}
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(int64(2), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, sql.ErrNoRows).Once(),
		store.EXPECT().ApplyTaskAdmission(int64(10), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once(),
	)
	s.Reconcile()
	for _, task := range tasks {
		id := task.TaskID()
		promoted := id == "10"
		require.Equal(t, !promoted, task.LifecycleState().Queued, id)
		require.Equal(t, !promoted, s.Runs.IsPaused(id), id)
		require.Equal(t, promoted, len(task.Wakeups()) > 0, id)
		require.Zero(t, s.Runs.InflightCount(id), id)
	}
}

func TestConcurrentResumesShareOneSlot(t *testing.T) {
	var tasks []Handle
	for _, id := range []string{"1", "2"} {
		tasks = append(tasks, admissionTask(dto.TaskInfo{ID: id}, LifecycleSnapshot{
			Paused: true, Status: "running", FirstRunAt: 1,
		}))
	}
	s, store, settings := admissionFixture(t, tasks...)
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	s.engine.(*controlEngine).readyFor = readyForAdmission
	for _, task := range tasks {
		startIdleTask(t, s.Runs, task)
		s.Runs.Pause(task.TaskID(), context.Canceled)
	}
	at := time.Unix(20, 1)
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(mock.Anything, "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once(),
		store.EXPECT().ApplyTaskAdmission(mock.Anything, "running", true, "resume", false, "running").Return(db.TaskAdmissionState{QueuedAt: &at, QueueMode: "resume"}, nil).Once(),
	)
	activity := mockcomponent.NewMockActivityWriter(t)
	s.Events.Writer = activity
	activity.EXPECT().Append(mock.Anything, dto.ActivityEvent{
		Worker: "system", Kind: "text", Summary: "已排队：达到并发上限 1，等待空位后自动开始",
	}).Return(1, nil).Once()

	start := make(chan struct{})
	var wg sync.WaitGroup
	var queued [2]bool
	var errs [2]error
	for i, task := range tasks {
		wg.Go(func() {
			<-start
			queued[i], errs[i] = s.ResumePaused(task, allowControl)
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
			settings.EXPECT().ConcurrencyLimit().Return(true, 1).Once()
			if tc.held {
				s.Runs.Pause("7", context.Canceled)
			}
			store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, tc.mode, tc.state.Queued, "running").
				Run(func(int64, string, bool, string, bool, string) {
					require.True(t, s.Runs.IsPaused("7"))
					require.Equal(t, tc.state, task.SnapshotLifecycle())
				}).Return(db.TaskAdmissionState{}, failure).Once()
			_, err := s.Admit(task, "resume")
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
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	s.Runs.BeginLLMCall("7")
	s.Reconcile()
	require.False(t, s.Runs.IsPaused("7"))
	require.Equal(t, 1, s.runningTaskCount(""))
	s.Runs.EndLLMCall("7")
	store.EXPECT().EnqueueTask(int64(7), "resume").Run(func(int64, string) {
		require.True(t, s.Runs.IsPaused("7"))
	}).Return(time.Time{}, "", errors.New("queue failed")).Once()
	s.Reconcile()
	require.False(t, task.LifecycleState().Queued)
	require.False(t, s.Runs.IsPaused("7"))
	require.Len(t, task.Wakeups(), 1)
}

func TestReconcileParksAndPromotesWhenModelRecovers(t *testing.T) {
	task := admissionTask(dto.TaskInfo{ID: "7", ExplorationID: 70}, LifecycleSnapshot{Status: "running", FirstRunAt: 1})
	s, store, settings := admissionFixture(t, task)
	startIdleTask(t, s.Runs, task)
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	at := time.Unix(20, 1)
	activity := mockcomponent.NewMockActivityWriter(t)
	s.Events.Writer = activity
	mock.InOrder(
		store.EXPECT().EnqueueTask(int64(7), "resume").Return(at, "resume", nil).Once(),
		activity.EXPECT().Append(task.Info(), dto.ActivityEvent{
			Worker: "system", Kind: "text", Summary: "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始",
		}).Return(1, nil).Once(),
	)
	s.Reconcile()
	parked := task.SnapshotLifecycle()
	require.True(t, parked.Queued)
	require.Equal(t, at.UnixNano(), parked.QueuedAt)
	require.Equal(t, "resume", parked.QueueMode)
	require.True(t, s.Runs.IsPaused("7"))
	require.Empty(t, task.Wakeups())

	s.engine.(*controlEngine).readyFor = readyForAdmission
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once()
	s.Reconcile()
	require.False(t, task.LifecycleState().Queued)
	require.Zero(t, task.SnapshotLifecycle().QueuedAt)
	require.False(t, s.Runs.IsPaused("7"))
	require.Len(t, task.Wakeups(), 1)
}

func TestAdmissionRejectsStaleHandleAfterRestore(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	old, current := admissionTask(info, LifecycleSnapshot{}), admissionTask(info, LifecycleSnapshot{})
	s, _, _ := admissionFixture(t, current)
	_, err := s.Admit(old, "resume")
	require.ErrorContains(t, err, "being deleted")
	require.Empty(t, current.Wakeups())
	require.Zero(t, s.Runs.InflightCount(info.ID))
}

func TestBeginTaskDeleteSerializesWithLifecycleLock(t *testing.T) {
	s, _, _ := admissionFixture(t)
	unlock := s.Runs.Registry.(*taskRegistry).lockAdmission()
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

	unlock := s.Runs.Registry.(*taskRegistry).lockAdmission()
	started := make(chan struct{})
	admitDone := make(chan error, 1)
	go func() {
		close(started)
		_, err := s.Admit(task, "resume")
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
	s.engine.(*controlEngine).readyFor = readyForAdmission
	s.Deadlines.markSettling("7")
	require.EqualValues(t, 70, s.Deadlines.Deadline(task))
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	at := time.Unix(80, 1)
	activity := mockcomponent.NewMockActivityWriter(t)
	s.Events.Writer = activity
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, "resume", false, "timeout").
			Run(func(int64, string, bool, string, bool, string) {
				require.True(t, s.Deadlines.IsSettling("7"))
				require.True(t, s.Runs.IsPaused("7"))
				require.Equal(t, "timeout", task.LifecycleState().Status)
			}).Return(db.TaskAdmissionState{QueuedAt: &at, QueueMode: "resume"}, nil).Once(),
		activity.EXPECT().Append(task.Info(), dto.ActivityEvent{
			Worker: "system", Kind: "text", Summary: "已排队：已有更早的任务等待运行，将按 FIFO 顺序自动开始",
		}).Return(1, nil).Once(),
		store.EXPECT().ApplyTaskAdmission(int64(1), "running", false, "", false, "running").
			Return(db.TaskAdmissionState{}, nil).Once(),
	)
	queued, err := s.Admit(task, "resume")
	require.NoError(t, err)
	require.True(t, queued)
	require.False(t, s.Deadlines.IsSettling("7"))
	require.Zero(t, s.Deadlines.Deadline(task))
	require.Equal(t, LifecycleSnapshot{Status: "running", Queued: true, QueueMode: "resume", QueuedAt: at.UnixNano()}, task.SnapshotLifecycle())
	s.Reconcile()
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
				require.False(t, s.Runs.Registry.(*taskRegistry).state().admissionMu.TryLock())
				require.True(t, s.Runs.IsDeleting("7"))
			}).Return(tc.row, tc.err).Once()
			s.AbortDelete("7")
			require.False(t, s.Runs.IsDeleting("7"))
			require.Equal(t, tc.wantPaused, s.Runs.IsPaused("7"))
			require.Equal(t, !tc.wantPaused, len(task.Wakeups()) > 0)
		})
	}
}
