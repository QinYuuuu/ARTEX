package task

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

type writesHandle struct {
	fixtureHandle
	state Lifecycle
}

func (h *writesHandle) Lifecycle() Lifecycle       { return h.state }
func (h *writesHandle) ApplyLifecycle(s Lifecycle) { h.state = s }

func writesRegistry(t *testing.T, handle *writesHandle) *Registry {
	t.Helper()
	registry := &Registry{}
	registry.Write(func(w Writer) { w.Put(handle); w.SetActive(handle.TaskID()) })
	return registry
}

func TestApplyAdmissionCommitsThenPublishes(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	queuedAt := time.Unix(0, 1234)
	completedAt := time.Unix(99, 0)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, "resume", true, "created").Run(func(int64, string, bool, string, bool, string) {
		require.Equal(t, Lifecycle{}, handle.state)
		require.False(t, registry.state().stateMu.TryLock())
	}).Return(db.TaskAdmissionState{QueueMode: "resume", QueuedAt: &queuedAt, CompletedAt: &completedAt}, nil).Once()
	require.NoError(t, ApplyAdmission(registry, store, "7", "created", "running", true, "resume", true))
	require.Equal(t, "running", handle.state.Status)
	require.True(t, handle.state.Queued)
	require.Equal(t, "resume", handle.state.QueueMode)
	require.Equal(t, queuedAt, handle.state.QueuedAt)
	require.Equal(t, completedAt, handle.state.CompletedAt)
}

func TestApplyAdmissionRejectsInvalidModeBeforeCommit(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	require.ErrorContains(t, ApplyAdmission(registry, store, "7", "created", "running", true, "other", false), "invalid queue mode")
	store.AssertNotCalled(t, "ApplyTaskAdmission")
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestApplyAdmissionWrapsConflict(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskAdmission(int64(7), "running", false, "", false, "created").Return(db.TaskAdmissionState{}, fmt.Errorf("store: %w", sql.ErrNoRows)).Once()
	err := ApplyAdmission(registry, store, "7", "created", "running", false, "", false)
	require.EqualError(t, err, `task 7 lifecycle changed before admission (expected status "created")`)
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestApplyPauseKeepsQueueMode(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7", state: Lifecycle{Queued: true, QueuedAt: time.Unix(5, 0)}}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskPause(int64(7)).Return("bootstrap", nil).Once()
	require.NoError(t, ApplyPause(registry, store, "7"))
	require.True(t, handle.state.Paused)
	require.False(t, handle.state.Queued)
	require.True(t, handle.state.QueuedAt.IsZero())
	require.Equal(t, "bootstrap", handle.state.QueueMode)
}

func TestApplyPauseWrapsConflict(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ApplyTaskPause(int64(7)).Return("", sql.ErrNoRows).Once()
	err := ApplyPause(registry, store, "7")
	require.EqualError(t, err, "task 7 is unavailable for pause")
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestEnqueueWrapsConflict(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().EnqueueTask(int64(7), "resume").Return(time.Time{}, "", sql.ErrNoRows).Once()
	err := Enqueue(registry, store, "7", "resume")
	require.EqualError(t, err, "task 7 is unavailable for enqueue")
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestEnqueuePublishesCommittedPosition(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	at := time.Unix(0, 777)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().EnqueueTask(int64(7), "resume").Return(at, "resume", nil).Once()
	require.NoError(t, Enqueue(registry, store, "7", "resume"))
	require.True(t, handle.state.Queued)
	require.Equal(t, at, handle.state.QueuedAt)
	require.Equal(t, "resume", handle.state.QueueMode)
}

func TestStampFirstRunPublishesOnlyOnce(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	deadline := time.Unix(1_000, 0)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().StampFirstRun(int64(7), 60).Return(&deadline, nil).Twice()
	got, err := StampFirstRun(registry, store, "7", 60)
	require.NoError(t, err)
	require.Equal(t, deadline.Unix(), got)
	require.False(t, handle.state.FirstRunAt.IsZero())
	require.Equal(t, deadline, handle.state.DeadlineAt)

	first := handle.state.FirstRunAt
	require.NoError(t, func() error {
		_, err := StampFirstRun(registry, store, "7", 60)
		return err
	}())
	require.Equal(t, first, handle.state.FirstRunAt, "first run stamp must not move")
}

func TestSetStatusGuardedPublishesOnlyForWinner(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().SetTerminalStatusGuarded(int64(7), "timeout").Return(true, nil).Once()
	won, err := SetStatusGuarded(registry, store, "7", "timeout")
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, "timeout", handle.state.Status)
	require.False(t, handle.state.CompletedAt.IsZero())

	handle2 := &writesHandle{fixtureHandle: "8"}
	registry2 := writesRegistry(t, handle2)
	store.EXPECT().SetTerminalStatusGuarded(int64(8), "done").Return(false, nil).Once()
	won, err = SetStatusGuarded(registry2, store, "8", "done")
	require.NoError(t, err)
	require.False(t, won)
	require.Equal(t, Lifecycle{}, handle2.state)
}

func TestSetStatusMirrorsCompletionRule(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().SetStatus(int64(7), "done").Return(nil).Once()
	store.EXPECT().SetStatus(int64(7), "running").Return(nil).Once()
	require.NoError(t, SetStatus(registry, store, "7", "done"))
	require.Equal(t, "done", handle.state.Status)
	require.False(t, handle.state.CompletedAt.IsZero())

	require.NoError(t, SetStatus(registry, store, "7", "running"))
	require.Equal(t, "running", handle.state.Status)
	require.True(t, handle.state.CompletedAt.IsZero())
}

func TestLifecycleWritesRequireStore(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	require.ErrorIs(t, ApplyAdmission(registry, nil, "7", "", "running", false, "", false), errExecutionUnavailable)
	require.ErrorIs(t, ApplyPause(registry, nil, "7"), errExecutionUnavailable)
	require.ErrorIs(t, Enqueue(registry, nil, "7", "resume"), errExecutionUnavailable)
	_, err := StampFirstRun(registry, nil, "7", 0)
	require.ErrorIs(t, err, errExecutionUnavailable)
	_, err = SetStatusGuarded(registry, nil, "7", "done")
	require.ErrorIs(t, err, errExecutionUnavailable)
	require.ErrorIs(t, SetStatus(registry, nil, "7", "done"), errExecutionUnavailable)
}

func TestLifecycleWritesRejectInvalidIDBeforeStoreAccess(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "bad"}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	require.Error(t, ApplyAdmission(registry, store, "bad", "created", "running", false, "", false))
	require.Error(t, ApplyPause(registry, store, "bad"))
	require.Error(t, Enqueue(registry, store, "bad", "resume"))
	_, err := StampFirstRun(registry, store, "bad", 60)
	require.Error(t, err)
	_, err = SetStatusGuarded(registry, store, "bad", "timeout")
	require.Error(t, err)
	require.Error(t, SetStatus(registry, store, "bad", "done"))
	require.Empty(t, store.Calls)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestExecutionWriteFailuresKeepPublishedState(t *testing.T) {
	initial := Lifecycle{Status: "running"}
	handle := &writesHandle{fixtureHandle: "7", state: initial}
	registry := writesRegistry(t, handle)
	store := mockdb.NewMockTaskStore(t)
	failure := errors.New("commit failed")
	store.EXPECT().StampFirstRun(int64(7), 60).Return(nil, failure).Once()
	store.EXPECT().SetTerminalStatusGuarded(int64(7), "timeout").Return(false, failure).Once()
	store.EXPECT().SetStatus(int64(7), "done").Return(failure).Once()
	_, err := StampFirstRun(registry, store, "7", 60)
	require.ErrorIs(t, err, failure)
	won, err := SetStatusGuarded(registry, store, "7", "timeout")
	require.ErrorIs(t, err, failure)
	require.False(t, won)
	require.ErrorIs(t, SetStatus(registry, store, "7", "done"), failure)
	require.Equal(t, initial, handle.state)
}
