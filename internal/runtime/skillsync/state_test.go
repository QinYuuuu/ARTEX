package skillsync

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestPublicationKeepsCommittedSnapshotAndReturnsOwnedValues(t *testing.T) {
	var state syncState
	before := dto.SkillSnapshot{Commit: "before", Directory: "snapshot-before"}
	require.NoError(t, state.publish(before, nil))
	failure := errors.New("checkpoint write failed")
	require.ErrorIs(t, state.publish(dto.SkillSnapshot{Commit: "after"}, func() error { return failure }), failure)
	out := state.Snapshot()
	require.Equal(t, before, *out.Current)
	require.True(t, out.Managed)
	out.Current.Commit = "caller mutation"
	require.Equal(t, before, *state.Snapshot().Current)

	entered, finish := make(chan struct{}), make(chan struct{})
	committed := make(chan error, 1)
	go func() {
		committed <- state.publish(dto.SkillSnapshot{Commit: "after"}, func() error {
			close(entered)
			<-finish
			return nil
		})
	}()
	<-entered
	// Snapshot cannot observe the new pointer until persistence has completed.
	observed := make(chan dto.SkillSyncStatus, 1)
	go func() { observed <- state.Snapshot() }()
	select {
	case <-observed:
		t.Error("snapshot escaped the checkpoint publication critical section")
	default:
	}
	close(finish)
	require.NoError(t, <-committed)
	require.Equal(t, "after", (<-observed).Current.Commit)
}

func TestConcurrentAdmissionAndStopShareOneOwner(t *testing.T) {
	var state syncState
	cfg := dto.SkillGitSource{IntervalSeconds: 60}
	entered, cancelled, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	require.NoError(t, state.start(t.Context(), cfg, func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		<-finish
		return ctx.Err()
	}))
	<-entered
	var attempts sync.WaitGroup
	for range 20 {
		attempts.Go(func() {
			err := state.start(t.Context(), cfg, func(context.Context) error {
				t.Error("overlapping sync was admitted")
				return nil
			})
			if !errors.Is(err, apperrors.ErrSkillSyncBusy) {
				t.Errorf("overlapping sync returned %v", err)
			}
		})
	}
	attempts.Wait()
	require.False(t, state.Due(cfg))
	before := state.Snapshot()
	*before.LastAttempt = time.Time{}
	require.False(t, state.Snapshot().LastAttempt.IsZero())
	stopped := make(chan struct{})
	go func() { state.Stop(); close(stopped) }()
	<-cancelled
	select {
	case <-stopped:
		t.Error("Stop returned before the operation released resources")
	default:
	}
	close(finish)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not join the operation")
	}
	require.False(t, state.Snapshot().Running)
	require.Equal(t, context.Canceled.Error(), state.Snapshot().LastError)
	require.ErrorIs(t, state.start(t.Context(), cfg, nil), context.Canceled)
	state.Stop()
}

func TestPushAdmissionIsIndependentOfSync(t *testing.T) {
	var state syncState
	release, err := state.BeginPush()
	require.NoError(t, err)
	_, err = state.BeginPush()
	require.ErrorIs(t, err, apperrors.ErrSkillSyncBusy)
	require.NoError(t, state.start(t.Context(), dto.SkillGitSource{}, func(context.Context) error { return nil }))
	state.Stop()
	status := state.Snapshot()
	require.NotNil(t, status.LastSuccess)
	*status.LastSuccess = time.Time{}
	require.False(t, state.Snapshot().LastSuccess.IsZero())
	release()
	release, err = state.BeginPush()
	require.NoError(t, err)
	release()
}
