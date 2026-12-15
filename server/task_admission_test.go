package server

import (
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func admissionServer(t *testing.T, tasks ...taskruntime.Handle) (*Server, *mockdb.MockTaskStore, *mockcomponent.MockSettings) {
	t.Helper()
	store := mockdb.NewMockTaskStore(t)

	s := testTaskServer(t, &Runtime{
		ctx: t.Context(), registry: registryForTest("", tasks...), taskStore: store,
	})
	settings := s.settings.(*mockcomponent.MockSettings)
	return s, store, settings
}

func readyForAdmission(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
	return &agent.Planner{}, &agent.Worker{}
}

// Change state immediately after the candidate snapshot, as a deadline
// coordinator can do without holding the scheduler's admission lock.
type changingQueuedTask struct {
	taskruntime.Handle
	afterSnapshot func()
}

func (h *changingQueuedTask) SnapshotLifecycle() taskruntime.LifecycleSnapshot {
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
			task := &changingQueuedTask{Handle: taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{
				Status: "running", Queued: true, QueueMode: "resume",
			})}
			task.afterSnapshot = func() {
				state := task.Lifecycle()
				state.Status = status
				task.ApplyLifecycle(state)
			}
			s, _, settings := admissionServer(t, task)
			settings.EXPECT().ConcurrencyLimit().Return(false, 0).Once()
			s.reconcileConcurrency()
			require.Equal(t, status, task.LifecycleState().Status)
			require.True(t, task.LifecycleState().Queued)
			require.Empty(t, task.Wakeups())
			require.False(t, s.runs.Started("7"))
			require.Zero(t, s.runs.InflightCount("7"))
		})
	}
}

// Only one slot remains. An unavailable model and a lost status comparison
// must both leave it available for the oldest remaining ready task.
func TestReconcileSkipsUnavailableAndConflictedEntries(t *testing.T) {
	var tasks []taskruntime.Handle
	for i, id := range []string{"7", "2", "10", "1"} {
		tasks = append(tasks, taskWithLifecycleForTest(dto.TaskInfo{ID: id}, taskruntime.LifecycleSnapshot{
			Queued: true, QueuedAt: int64(i + 1), QueueMode: "resume", Status: "running",
		}))
	}
	s, store, settings := admissionServer(t, tasks...)
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Once()
	s.reader = taskReader{Runs: s.runs, resolve: func(h taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		if h.TaskID() == "7" {
			return nil, nil
		}
		return readyForAdmission(h)
	}}
	for _, task := range tasks {
		s.runs.Pause(task.TaskID(), agent.AbortPausedByUser)
		startIdleTask(t, s.runs, task)
	}
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(int64(2), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, sql.ErrNoRows).Once(),
		store.EXPECT().ApplyTaskAdmission(int64(10), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once(),
	)
	s.reconcileConcurrency()
	for _, task := range tasks {
		id := task.TaskID()
		promoted := id == "10"
		require.Equal(t, !promoted, task.LifecycleState().Queued, id)
		require.Equal(t, !promoted, s.runs.IsPaused(id), id)
		require.Equal(t, promoted, len(task.Wakeups()) > 0, id)
		require.Zero(t, s.runs.InflightCount(id), id)
	}
}

func TestConcurrentResumesShareOneSlot(t *testing.T) {
	var tasks []taskruntime.Handle
	for _, id := range []string{"1", "2"} {
		tasks = append(tasks, taskWithLifecycleForTest(dto.TaskInfo{ID: id}, taskruntime.LifecycleSnapshot{
			Paused: true, Status: "running", FirstRunAt: 1,
		}))
	}
	s, store, settings := admissionServer(t, tasks...)
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	s.reader = taskReader{Runs: s.runs, resolve: readyForAdmission}
	for _, task := range tasks {
		startIdleTask(t, s.runs, task)
		s.runs.Pause(task.TaskID(), agent.AbortPausedByUser)
	}
	at := time.Unix(20, 1)
	mock.InOrder(
		store.EXPECT().ApplyTaskAdmission(mock.Anything, "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once(),
		store.EXPECT().ApplyTaskAdmission(mock.Anything, "running", true, "resume", false, "running").Return(db.TaskAdmissionState{QueuedAt: &at, QueueMode: "resume"}, nil).Once(),
	)
	activity := mockcomponent.NewMockActivityWriter(t)
	s.events.Writer = activity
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
			queued[i], errs[i] = s.admitPausedTask(task)
		})
	}
	close(start)
	wg.Wait()
	require.NotEqual(t, queued[0], queued[1])
	for i, task := range tasks {
		require.NoError(t, errs[i])
		require.Equal(t, queued[i], task.LifecycleState().Queued)
		require.False(t, task.LifecycleState().Paused)
		require.Equal(t, queued[i], s.runs.IsPaused(task.TaskID()))
		require.Zero(t, s.runs.InflightCount(task.TaskID()))
	}
	require.Equal(t, 1, s.runningTaskCount(""))
}

func TestAdmissionFailureRestoresOnlyNewBarrier(t *testing.T) {
	failure := errors.New("admission failed")
	for _, tc := range []struct {
		name  string
		state taskruntime.LifecycleSnapshot
		held  bool
		mode  string
	}{
		{"new hold", taskruntime.LifecycleSnapshot{Status: "running"}, false, "resume"},
		{"paused", taskruntime.LifecycleSnapshot{Status: "running", Paused: true}, true, "resume"},
		{"bootstrap requeued", taskruntime.LifecycleSnapshot{Status: "running", Queued: true, QueueMode: "bootstrap", QueuedAt: 123}, true, "bootstrap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, tc.state)
			s, store, settings := admissionServer(t, task)
			settings.EXPECT().ConcurrencyLimit().Return(true, 1).Once()
			if tc.held {
				s.runs.Pause("7", agent.AbortPausedByUser)
			}
			store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, tc.mode, tc.state.Queued, "running").
				Run(func(int64, string, bool, string, bool, string) {
					require.True(t, s.runs.IsPaused("7"))
					require.Equal(t, tc.state, task.SnapshotLifecycle())
				}).Return(db.TaskAdmissionState{}, failure).Once()
			_, err := s.admitTask(task, "resume")
			require.ErrorIs(t, err, failure)
			require.Equal(t, tc.state, task.SnapshotLifecycle())
			require.Equal(t, tc.held, s.runs.IsPaused("7"))
			require.Zero(t, s.runs.InflightCount("7"))
		})
	}
}

func TestReconcileUnavailableModelWaitsForCallsAndCompensatesOnFailure(t *testing.T) {
	task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{Status: "running", FirstRunAt: 1})
	s, store, settings := admissionServer(t, task)
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	s.runs.BeginLLMCall("7")
	s.reconcileConcurrency()
	require.False(t, s.runs.IsPaused("7"))
	require.Equal(t, 1, s.runningTaskCount(""))
	s.runs.EndLLMCall("7")
	store.EXPECT().EnqueueTask(int64(7), "resume").Run(func(int64, string) {
		require.True(t, s.runs.IsPaused("7"))
	}).Return(time.Time{}, "", errors.New("queue failed")).Once()
	s.reconcileConcurrency()
	require.False(t, task.LifecycleState().Queued)
	require.False(t, s.runs.IsPaused("7"))
	require.Len(t, task.Wakeups(), 1)
}

func TestReconcileParksAndPromotesWhenModelRecovers(t *testing.T) {
	task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7", ExplorationID: 70}, taskruntime.LifecycleSnapshot{Status: "running", FirstRunAt: 1})
	s, store, settings := admissionServer(t, task)
	startIdleTask(t, s.runs, task)
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	at := time.Unix(20, 1)
	activity := mockcomponent.NewMockActivityWriter(t)
	s.events.Writer = activity
	mock.InOrder(
		store.EXPECT().EnqueueTask(int64(7), "resume").Return(at, "resume", nil).Once(),
		activity.EXPECT().Append(task.Info(), dto.ActivityEvent{
			Worker: "system", Kind: "text", Summary: "已排队：当前没有可运行的 LLM 配置，配置恢复后自动开始",
		}).Return(1, nil).Once(),
	)
	s.reconcileConcurrency()
	parked := task.SnapshotLifecycle()
	require.True(t, parked.Queued)
	require.Equal(t, at.UnixNano(), parked.QueuedAt)
	require.Equal(t, "resume", parked.QueueMode)
	require.True(t, s.runs.IsPaused("7"))
	require.Empty(t, task.Wakeups())

	s.reader = taskReader{Runs: s.runs, resolve: readyForAdmission}
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once()
	s.reconcileConcurrency()
	require.False(t, task.LifecycleState().Queued)
	require.Zero(t, task.SnapshotLifecycle().QueuedAt)
	require.False(t, s.runs.IsPaused("7"))
	require.Len(t, task.Wakeups(), 1)
}

func TestAdmissionRejectsStaleHandleAfterRestore(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	old, current := newTestHandle(info), newTestHandle(info)
	s, _, _ := admissionServer(t, current)
	_, err := s.admitTask(old, "resume")
	require.ErrorContains(t, err, "being deleted")
	require.Empty(t, current.Wakeups())
	require.Zero(t, s.runs.InflightCount(info.ID))
}
