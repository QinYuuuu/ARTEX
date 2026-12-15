package task

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestKillWorkCancelsOnlyThatWorkWithNamedCause(t *testing.T) {
	e := &WorkControl{}
	execCtx := t.Context()
	workCtx, workCancel := context.WithCancelCause(execCtx)
	e.RegisterWork(42, workCancel)
	if err := e.KillWork(42); err != nil {
		t.Fatal(err)
	}
	require.ErrorIs(t, context.Cause(workCtx), apperrors.AbortKilledByPlanner)
	if execCtx.Err() != nil {
		t.Fatal("kill_work cancelled the entire task context")
	}
	_, complete := e.DetachWork(42)
	complete(nil)
}

func TestControlWorkCarriesUserActionCause(t *testing.T) {
	for _, tc := range []struct {
		action string
		code   string
	}{
		{action: "pause", code: "work_paused_by_user"},
		{action: "cancel", code: "work_cancelled_by_user"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			e := &WorkControl{}
			ctx, cancel := context.WithCancelCause(context.Background())
			e.RegisterWork(42, cancel)
			done := make(chan error, 1)
			go func() { done <- e.ControlWork(context.Background(), 42, tc.action) }()
			<-ctx.Done()
			var cause *apperrors.AbortCause
			require.ErrorAs(t, context.Cause(ctx), &cause)
			require.Equal(t, tc.code, cause.Code)
			action, complete := e.DetachWork(42)
			if action != tc.action {
				t.Fatalf("action=%q, want %q", action, tc.action)
			}
			complete(nil)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestControlWorkReturnsSettlementError(t *testing.T) {
	e := &WorkControl{}
	ctx, cancel := context.WithCancelCause(context.Background())
	e.RegisterWork(42, cancel)
	done := make(chan error, 1)
	go func() { done <- e.ControlWork(context.Background(), 42, "pause") }()
	<-ctx.Done()
	_, complete := e.DetachWork(42)
	want := errors.New("pause persistence failed")
	complete(want)
	if err := <-done; !errors.Is(err, want) {
		t.Fatalf("ControlWork error=%v, want %v", err, want)
	}
}

func TestControlWorkWaitHonorsContextAndReleasesReservation(t *testing.T) {
	e := &WorkControl{}
	_, cancel := context.WithCancelCause(context.Background())
	e.RegisterWork(42, cancel)
	waitCtx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := e.ControlWork(waitCtx, 42, "pause"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ControlWork error=%v, want deadline exceeded", err)
	}

	action, complete := e.DetachWork(42)
	require.Empty(t, action)
	complete(nil)
}

func TestControlWorkRejectsConcurrentController(t *testing.T) {
	e := &WorkControl{}
	ctx, cancel := context.WithCancelCause(context.Background())
	e.RegisterWork(42, cancel)
	first := make(chan error, 1)
	go func() { first <- e.ControlWork(context.Background(), 42, "pause") }()
	<-ctx.Done()
	if err := e.ControlWork(context.Background(), 42, "cancel"); !errors.Is(err, errWorkControlConflict) {
		t.Fatalf("second control error=%v, want conflict", err)
	}
	action, complete := e.DetachWork(42)
	if action != "pause" {
		t.Fatalf("winning action=%q, want pause", action)
	}
	complete(nil)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

// After the worker-message rework, the human-message path no longer goes through
// ControlWork with an "intervene" action — it runs the intent in a dedicated
// goroutine (runDetachedIntent) and pauses, if needed, with the ordinary "pause"
// action. Guard that ControlWork only knows pause|cancel so a reintroduced
// "intervene" caller fails loudly instead of silently no-op'ing.
func TestControlWorkRejectsRemovedInterveneAction(t *testing.T) {
	e := &WorkControl{}
	err := e.ControlWork(context.Background(), 1, "intervene")
	if err == nil || !containsUnsupported(err) {
		t.Fatalf("intervene should be unsupported, got %v", err)
	}
}

// A control request for an intent with no live work is a conflict, not a panic or
// a silent success — the same guard the message handler relies on when a run has
// already finished between the UI read and the request.
func TestControlWorkConflictsWhenNoWorkRegistered(t *testing.T) {
	e := &WorkControl{}
	err := e.ControlWork(context.Background(), 42, "pause")
	if !errors.Is(err, errWorkControlConflict) {
		t.Fatalf("pause with no work = %v, want errWorkControlConflict", err)
	}
}

func containsUnsupported(err error) bool {
	return err != nil && !errors.Is(err, errWorkControlConflict) &&
		strings.Contains(err.Error(), "unsupported work action")
}

func TestSteeringIsFIFOAndScopedToOneRun(t *testing.T) {
	var control WorkControl
	_, cancel := context.WithCancelCause(t.Context())
	control.RegisterWork(42, cancel)
	for _, msg := range []string{"first", "second", "stale"} {
		require.NoError(t, control.SteerWork(42, msg))
	}
	for _, want := range []string{"first", "second"} {
		got, ok := control.DrainSteer(42)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	_, complete := control.DetachWork(42)
	complete(nil)
	require.Error(t, control.SteerWork(42, "late"))
	_, cancel = context.WithCancelCause(t.Context())
	control.RegisterWork(42, cancel)
	_, ok := control.DrainSteer(42)
	require.False(t, ok)
	_, complete = control.DetachWork(42)
	complete(nil)
}
