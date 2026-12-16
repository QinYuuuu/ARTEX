package task

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/require"
)

func writesRegistry(id string, initial LifecycleSnapshot) (*taskstate.Index, taskstate.Handle) {
	handle := taskstate.NewHandle(dto.TaskInfo{ID: id}, initial, LLMState{}, nil)
	registry := &taskstate.Index{}
	registry.Write(func(w taskstate.Writer) { w.Put(handle); w.SetActive(id) })
	return registry, handle
}

func TestApplyAdmissionCommitsThenPublishes(t *testing.T) {
	category := int64(3)
	initial := dto.TaskLifecycle{
		Name: "task", PinnedAt: 5, CategoryID: &category, CategoryName: "category",
		SourceTaskIDs: []int64{1}, CompanyIDs: []int64{2}, Status: "created", Paused: true,
	}
	registry, handle := writesRegistry("7", initial)
	queued := time.Unix(1_700_000_000, 123_456_789)
	completed, first, deadline := queued.Add(time.Second), queued.Add(2*time.Second), queued.Add(3*time.Second)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, "resume", true, "created").Run(func(int64, string, bool, string, bool, string) {
		require.Equal(t, initial, handle.SnapshotLifecycle())
		requireLockHeld(t, registry.LockStateChange)
	}).Return(db.TaskAdmissionState{
		QueueMode: "bootstrap", QueuedAt: &queued, CompletedAt: &completed, FirstRunAt: &first, DeadlineAt: &deadline,
	}, nil).Once()
	require.NoError(t, applyAdmission(registry, store, "7", "created", "running", true, "resume", true))
	want := initial
	want.Status, want.Paused, want.Queued, want.QueueMode = "running", false, true, "bootstrap"
	want.QueuedAt, want.CompletedAt = queued.UnixNano(), completed.Unix()
	want.FirstRunAt, want.DeadlineAt = first.Unix(), deadline.Unix()
	require.Equal(t, want, handle.SnapshotLifecycle())

	// A subsequent commit can clear all four timestamps without touching scope.
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "running").Return(db.TaskAdmissionState{}, nil).Once()
	require.NoError(t, applyAdmission(registry, store, "7", "running", "running", false, "resume", false))
	want = initial
	want.Status, want.Paused = "running", false
	require.Equal(t, want, handle.SnapshotLifecycle())
}

func TestApplyAdmissionRejectsInvalidModeBeforeCommit(t *testing.T) {
	registry, handle := writesRegistry("7", LifecycleSnapshot{})
	store := mockdb.NewMockTaskStore(t)
	require.ErrorContains(t, applyAdmission(registry, store, "7", "created", "running", true, "other", false), "invalid queue mode")
	store.AssertNotCalled(t, "ApplyTaskAdmission")
	require.Equal(t, LifecycleSnapshot{}, handle.SnapshotLifecycle())
}

func TestApplyAdmissionWrapsConflict(t *testing.T) {
	registry, handle := writesRegistry("7", LifecycleSnapshot{})
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "created").Return(db.TaskAdmissionState{}, fmt.Errorf("store: %w", sql.ErrNoRows)).Once()
	err := applyAdmission(registry, store, "7", "created", "running", false, "", false)
	require.EqualError(t, err, `task 7 lifecycle changed before admission (expected status "created")`)
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, LifecycleSnapshot{}, handle.SnapshotLifecycle())
}

func TestApplyPauseKeepsQueueMode(t *testing.T) {
	registry, handle := writesRegistry("7", LifecycleSnapshot{Queued: true, QueuedAt: 5_000_000_000})
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskPause(int64(7)).Return("bootstrap", nil).Once()
	require.NoError(t, applyPause(registry, store.ApplyTaskPause, "7"))
	require.Equal(t, LifecycleSnapshot{Paused: true, QueueMode: "bootstrap"}, handle.SnapshotLifecycle())
}

func TestApplyPauseWrapsConflict(t *testing.T) {
	registry, handle := writesRegistry("7", LifecycleSnapshot{})
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", sql.ErrNoRows).Once()
	err := applyPause(registry, store.ApplyTaskPause, "7")
	require.EqualError(t, err, "task 7 is unavailable for pause")
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, LifecycleSnapshot{}, handle.SnapshotLifecycle())
}

func TestEnqueueWrapsConflict(t *testing.T) {
	registry, handle := writesRegistry("7", LifecycleSnapshot{})
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().EnqueueTask(int64(7), "resume").Return(time.Time{}, "", sql.ErrNoRows).Once()
	err := enqueue(registry, store, "7", "resume")
	require.EqualError(t, err, "task 7 is unavailable for enqueue")
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, LifecycleSnapshot{}, handle.SnapshotLifecycle())
}

func TestEnqueuePublishesCommittedPosition(t *testing.T) {
	registry, handle := writesRegistry("7", LifecycleSnapshot{})
	at := time.Unix(0, 777)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().EnqueueTask(int64(7), "resume").Return(at, "resume", nil).Once()
	require.NoError(t, enqueue(registry, store, "7", "resume"))
	require.Equal(t, LifecycleSnapshot{Queued: true, QueuedAt: at.UnixNano(), QueueMode: "resume"}, handle.SnapshotLifecycle())
}

func TestStampFirstRunPublishesStoredTimes(t *testing.T) {
	first := time.Unix(940, 123000)
	deadline := first.Add(time.Minute)
	initial := LifecycleSnapshot{FirstRunAt: 1, Queued: true, QueuedAt: 1_700_000_000_123_456_789, QueueMode: "resume"}
	registry, handle := writesRegistry("7", initial)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().StampFirstRun(int64(7), 60).Return(first, &deadline, nil).Twice()
	for range 2 {
		got, err := stampFirstRun(registry, store, "7", 60)
		require.NoError(t, err)
		require.Equal(t, deadline.Unix(), got)
		want := initial
		want.FirstRunAt, want.DeadlineAt = first.Unix(), deadline.Unix()
		require.Equal(t, want, handle.SnapshotLifecycle())
	}
}

func TestStampFirstRunWithoutDeadline(t *testing.T) {
	first := time.Unix(940, 0)
	registry, handle := writesRegistry("7", LifecycleSnapshot{DeadlineAt: 1})
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().StampFirstRun(int64(7), 0).Return(first, nil, nil).Once()
	got, err := stampFirstRun(registry, store, "7", 0)
	require.NoError(t, err)
	require.Zero(t, got)
	require.Equal(t, LifecycleSnapshot{FirstRunAt: first.Unix()}, handle.SnapshotLifecycle())
}

func TestSetStatusGuardedPublishesOnlyForWinner(t *testing.T) {
	completed := time.Unix(500, 321000)
	registry, handle := writesRegistry("7", LifecycleSnapshot{CompletedAt: 1})
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().SetTerminalStatusGuarded(int64(7), "timeout").Return(true, completed, nil).Once()
	won, err := setStatusGuarded(registry, store, "7", "timeout")
	require.NoError(t, err)
	require.True(t, won)
	before := handle.SnapshotLifecycle()
	require.Equal(t, LifecycleSnapshot{Status: "timeout", CompletedAt: completed.Unix()}, before)

	store.EXPECT().SetTerminalStatusGuarded(int64(7), "done").Return(false, time.Time{}, nil).Once()
	won, err = setStatusGuarded(registry, store, "7", "done")
	require.NoError(t, err)
	require.False(t, won)
	require.Equal(t, before, handle.SnapshotLifecycle())
}

func TestSetStatusPublishesStoredCompletionTime(t *testing.T) {
	completed := time.Unix(600, 123000)
	registry, handle := writesRegistry("7", LifecycleSnapshot{CompletedAt: 1})
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().SetStatus(int64(7), "done").Return(&completed, nil).Once()
	store.EXPECT().SetStatus(int64(7), "running").Return(nil, nil).Once()
	require.NoError(t, setStatus(registry, store, "7", "done"))
	require.Equal(t, LifecycleSnapshot{Status: "done", CompletedAt: completed.Unix()}, handle.SnapshotLifecycle())

	require.NoError(t, setStatus(registry, store, "7", "running"))
	require.Equal(t, LifecycleSnapshot{Status: "running"}, handle.SnapshotLifecycle())
}

func TestLifecycleWritesRequireStore(t *testing.T) {
	registry, _ := writesRegistry("7", LifecycleSnapshot{})
	require.ErrorIs(t, applyAdmission(registry, nil, "7", "", "running", false, "", false), errExecutionUnavailable)
	require.ErrorIs(t, applyPause(registry, nil, "7"), errExecutionUnavailable)
	require.ErrorIs(t, enqueue(registry, nil, "7", "resume"), errExecutionUnavailable)
	_, err := stampFirstRun(registry, nil, "7", 0)
	require.ErrorIs(t, err, errExecutionUnavailable)
	_, err = setStatusGuarded(registry, nil, "7", "done")
	require.ErrorIs(t, err, errExecutionUnavailable)
	require.ErrorIs(t, setStatus(registry, nil, "7", "done"), errExecutionUnavailable)
}

func TestLifecycleWritesRejectInvalidIDBeforeStoreAccess(t *testing.T) {
	registry, handle := writesRegistry("bad", LifecycleSnapshot{})
	store := mockdb.NewMockTaskStore(t)
	require.Error(t, applyAdmission(registry, store, "bad", "created", "running", false, "", false))
	require.Error(t, applyPause(registry, store.ApplyTaskPause, "bad"))
	require.Error(t, enqueue(registry, store, "bad", "resume"))
	_, err := stampFirstRun(registry, store, "bad", 60)
	require.Error(t, err)
	_, err = setStatusGuarded(registry, store, "bad", "timeout")
	require.Error(t, err)
	require.Error(t, setStatus(registry, store, "bad", "done"))
	require.Empty(t, store.Calls)
	require.Equal(t, LifecycleSnapshot{}, handle.SnapshotLifecycle())
}

func TestExecutionWriteFailuresKeepPublishedState(t *testing.T) {
	initial := LifecycleSnapshot{Status: "running"}
	registry, handle := writesRegistry("7", initial)
	store := mockdb.NewMockTaskStore(t)
	failure := errors.New("commit failed")
	store.EXPECT().StampFirstRun(int64(7), 60).Return(time.Time{}, nil, failure).Once()
	store.EXPECT().SetTerminalStatusGuarded(int64(7), "timeout").Return(false, time.Time{}, failure).Once()
	store.EXPECT().SetStatus(int64(7), "done").Return(nil, failure).Once()
	_, err := stampFirstRun(registry, store, "7", 60)
	require.ErrorIs(t, err, failure)
	won, err := setStatusGuarded(registry, store, "7", "timeout")
	require.ErrorIs(t, err, failure)
	require.False(t, won)
	require.ErrorIs(t, setStatus(registry, store, "7", "done"), failure)
	require.Equal(t, initial, handle.SnapshotLifecycle())
}
