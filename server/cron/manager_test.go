package cron

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestManagerStopCancelsAllBeforeWaiting(t *testing.T) {
	var m Manager
	firstCancelled, secondCancelled := make(chan struct{}), make(chan struct{})
	cleanup := make(chan struct{})
	var stopped atomic.Int32
	require.True(t, m.Go(t.Context(), "first", func(ctx context.Context) {
		<-ctx.Done()
		close(firstCancelled)
		<-secondCancelled
		<-cleanup
		stopped.Add(1)
	}))
	require.True(t, m.Go(t.Context(), "second", func(ctx context.Context) {
		<-ctx.Done()
		close(secondCancelled)
		<-firstCancelled
		stopped.Add(1)
	}))
	done := make(chan struct{})
	go func() { m.Stop(); close(done) }()
	await(t, firstCancelled)
	await(t, secondCancelled)
	select {
	case <-done:
		t.Fatal("Stop returned before worker cleanup")
	default:
	}
	close(cleanup)
	await(t, done)
	require.EqualValues(t, 2, stopped.Load())
	require.False(t, m.Go(t.Context(), "late", func(context.Context) { t.Error("started after Stop") }))
	m.Stop()
}

func TestManagerConcurrentStartAndStop(t *testing.T) {
	var m Manager
	var calls atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.Start(t.Context(), "resource", func(ctx context.Context) func() {
				calls.Add(1)
				return func() { require.ErrorIs(t, ctx.Err(), context.Canceled) }
			})
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, calls.Load())
	for range 32 {
		wg.Add(1)
		go func() { defer wg.Done(); m.Stop() }()
	}
	wg.Wait()
}

func TestManagerStopCancelsResourcePreparation(t *testing.T) {
	var m Manager
	preparing, started, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var cleaned atomic.Bool
	go func() {
		defer close(started)
		m.Start(t.Context(), "resource", func(ctx context.Context) func() {
			close(preparing)
			<-ctx.Done()
			return func() { cleaned.Store(true) }
		})
	}()
	await(t, preparing)
	go func() { m.Stop(); close(stopped) }()
	await(t, started)
	await(t, stopped)
	require.True(t, cleaned.Load())
}

func TestManagerPreservesParentValuesAndCancellationCause(t *testing.T) {
	type key struct{}
	parent, cancel := context.WithCancelCause(context.WithValue(t.Context(), key{}, "value"))
	var m Manager
	done := make(chan struct{})
	require.True(t, m.Go(parent, "worker", func(ctx context.Context) {
		defer close(done)
		<-ctx.Done()
		require.Equal(t, "value", ctx.Value(key{}))
		require.ErrorIs(t, context.Cause(ctx), context.DeadlineExceeded)
	}))
	cancel(context.DeadlineExceeded)
	await(t, done)
	m.Stop()
}

func TestPollWakeAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	wake := make(chan struct{}, 1)
	runs, done := make(chan struct{}, 2), make(chan struct{})
	go func() {
		defer close(done)
		Poll(ctx, time.Hour, wake, func() { runs <- struct{}{} })
	}()
	await(t, runs)
	wake <- struct{}{}
	await(t, runs)
	cancel()
	await(t, done)
	Poll(ctx, time.Hour, wake, func() { t.Error("poll ran after cancellation") })
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not finish")
	}
}

func TestSubmitRunsEachInvocationAndStopJoinsAll(t *testing.T) {
	var jobs Manager
	entered, cancelled := make(chan struct{}, 2), make(chan struct{}, 2)
	release := make(chan struct{})
	for range 2 {
		require.True(t, jobs.Submit(t.Context(), func(ctx context.Context) {
			entered <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			<-release
		}))
	}
	await(t, entered)
	await(t, entered)
	done := make(chan struct{})
	go func() { jobs.Stop(); close(done) }()
	await(t, cancelled)
	await(t, cancelled)
	select {
	case <-done:
		t.Fatal("Stop returned while submitted work still held resources")
	default:
	}
	close(release)
	await(t, done)
	require.Empty(t, jobs.pending, "completed submissions must not accumulate tracking entries")
	require.False(t, jobs.Submit(t.Context(), func(context.Context) { t.Error("accepted work after Stop") }))
}
