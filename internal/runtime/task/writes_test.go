package task

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type writesHandle struct {
	fixtureHandle
	state Lifecycle
}

func (h *writesHandle) Lifecycle() Lifecycle       { return h.state }
func (h *writesHandle) ApplyLifecycle(s Lifecycle) { h.state = s }

type writesStore struct {
	admitCommit AdmissionCommit
	admitErr    error
	pauseMode   string
	pauseErr    error
	enqueueAt   time.Time
	enqueueMode string
	enqueueErr  error
	deadline    *time.Time
	stampErr    error
	won         bool
	guardedErr  error
	terminal    bool
	statusErr   error

	admitCalls, pauseCalls, enqueueCalls, stampCalls, guardedCalls, statusCalls int
	admitArgs                                                                   struct {
		id, expected, status, mode string
		queued, preserve           bool
	}
}

func (s *writesStore) ApplyAdmission(id, expected, status string, queued bool, mode string, preserve bool) (AdmissionCommit, error) {
	s.admitCalls++
	s.admitArgs = struct {
		id, expected, status, mode string
		queued, preserve           bool
	}{id, expected, status, mode, queued, preserve}
	return s.admitCommit, s.admitErr
}

func (s *writesStore) ApplyPause(id string) (string, error) {
	s.pauseCalls++
	return s.pauseMode, s.pauseErr
}

func (s *writesStore) Enqueue(id, mode string) (time.Time, string, error) {
	s.enqueueCalls++
	return s.enqueueAt, s.enqueueMode, s.enqueueErr
}

func (s *writesStore) StampFirstRun(id string, timeoutSeconds int) (*time.Time, error) {
	s.stampCalls++
	return s.deadline, s.stampErr
}

func (s *writesStore) SetTerminalStatusGuarded(id, status string) (bool, error) {
	s.guardedCalls++
	return s.won, s.guardedErr
}

func (s *writesStore) SetStatus(id, status string) (bool, error) {
	s.statusCalls++
	return s.terminal, s.statusErr
}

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
	store := &writesStore{admitCommit: AdmissionCommit{
		QueueMode: "resume", QueuedAt: &queuedAt, CompletedAt: &completedAt,
	}}
	require.NoError(t, ApplyAdmission(registry, store, "7", "created", "running", true, "resume", true))
	require.Equal(t, 1, store.admitCalls)
	require.Equal(t, "created", store.admitArgs.expected)
	require.Equal(t, "running", store.admitArgs.status)
	require.Equal(t, "resume", store.admitArgs.mode)
	require.True(t, store.admitArgs.queued)
	require.True(t, store.admitArgs.preserve)
	require.Equal(t, "running", handle.state.Status)
	require.True(t, handle.state.Queued)
	require.Equal(t, "resume", handle.state.QueueMode)
	require.Equal(t, queuedAt, handle.state.QueuedAt)
	require.Equal(t, completedAt, handle.state.CompletedAt)
}

func TestApplyAdmissionRejectsInvalidModeBeforeCommit(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := &writesStore{}
	require.ErrorContains(t, ApplyAdmission(registry, store, "7", "created", "running", true, "other", false), "invalid queue mode")
	require.Zero(t, store.admitCalls)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestApplyAdmissionWrapsConflict(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	cause := fmt.Errorf("store: %w", ErrLifecycleConflict)
	store := &writesStore{admitErr: cause}
	err := ApplyAdmission(registry, store, "7", "created", "running", false, "", false)
	require.EqualError(t, err, `task 7 lifecycle changed before admission (expected status "created")`)
	require.ErrorIs(t, err, cause)
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestApplyPauseKeepsQueueMode(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7", state: Lifecycle{Queued: true, QueuedAt: time.Unix(5, 0)}}
	registry := writesRegistry(t, handle)
	store := &writesStore{pauseMode: "bootstrap"}
	require.NoError(t, ApplyPause(registry, store, "7"))
	require.True(t, handle.state.Paused)
	require.False(t, handle.state.Queued)
	require.True(t, handle.state.QueuedAt.IsZero())
	require.Equal(t, "bootstrap", handle.state.QueueMode)
}

func TestApplyPauseWrapsConflict(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	err := ApplyPause(registry, &writesStore{pauseErr: ErrLifecycleConflict}, "7")
	require.EqualError(t, err, "task 7 is unavailable for pause")
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestEnqueueWrapsConflict(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	err := Enqueue(registry, &writesStore{enqueueErr: ErrLifecycleConflict}, "7", "resume")
	require.EqualError(t, err, "task 7 is unavailable for enqueue")
	require.ErrorIs(t, err, ErrLifecycleConflict)
	require.Equal(t, Lifecycle{}, handle.state)
}

func TestEnqueuePublishesCommittedPosition(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	at := time.Unix(0, 777)
	require.NoError(t, Enqueue(registry, &writesStore{enqueueAt: at, enqueueMode: "resume"}, "7", "resume"))
	require.True(t, handle.state.Queued)
	require.Equal(t, at, handle.state.QueuedAt)
	require.Equal(t, "resume", handle.state.QueueMode)
}

func TestStampFirstRunPublishesOnlyOnce(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	deadline := time.Unix(1_000, 0)
	got, err := StampFirstRun(registry, &writesStore{deadline: &deadline}, "7", 60)
	require.NoError(t, err)
	require.Equal(t, deadline.Unix(), got)
	require.False(t, handle.state.FirstRunAt.IsZero())
	require.Equal(t, deadline, handle.state.DeadlineAt)

	first := handle.state.FirstRunAt
	require.NoError(t, func() error {
		_, err := StampFirstRun(registry, &writesStore{deadline: &deadline}, "7", 60)
		return err
	}())
	require.Equal(t, first, handle.state.FirstRunAt, "first run stamp must not move")
}

func TestSetStatusGuardedPublishesOnlyForWinner(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	store := &writesStore{won: true}
	won, err := SetStatusGuarded(registry, store, "7", "timeout")
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, "timeout", handle.state.Status)
	require.False(t, handle.state.CompletedAt.IsZero())

	handle2 := &writesHandle{fixtureHandle: "8"}
	registry2 := writesRegistry(t, handle2)
	store2 := &writesStore{won: false}
	won, err = SetStatusGuarded(registry2, store2, "8", "done")
	require.NoError(t, err)
	require.False(t, won)
	require.Equal(t, Lifecycle{}, handle2.state)
}

func TestSetStatusMirrorsCompletionRule(t *testing.T) {
	handle := &writesHandle{fixtureHandle: "7"}
	registry := writesRegistry(t, handle)
	require.NoError(t, SetStatus(registry, &writesStore{terminal: true}, "7", "done"))
	require.Equal(t, "done", handle.state.Status)
	require.False(t, handle.state.CompletedAt.IsZero())

	require.NoError(t, SetStatus(registry, &writesStore{terminal: false}, "7", "running"))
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
