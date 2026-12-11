package cron

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type collectFunc func(context.Context, time.Time) error

func (f collectFunc) Collect(ctx context.Context, now time.Time) error { return f(ctx, now) }

func TestGCStopWaitsForActiveCollection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time, 1)
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	g := &evidenceGC{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(g.done)
		runEvidenceGC(ctx, collectFunc(func(ctx context.Context, _ time.Time) error {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-release
			return ctx.Err()
		}), ticks)
	}()
	ticks <- time.Now()
	<-entered
	stopped := make(chan struct{})
	go func() { g.Stop(); close(stopped) }()
	<-canceled
	select {
	case <-stopped:
		t.Fatal("Stop returned before the collector released resources")
	default:
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not join the collector")
	}
	g.Stop()
}

func TestGCStartsOnlyOnceAndCannotRestartAfterStop(t *testing.T) {
	var g evidenceGC
	collector := collectFunc(func(context.Context, time.Time) error { t.Error("unexpected early collection"); return nil })
	g.Start(t.Context(), collector)
	done := g.done
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() { g.Start(t.Context(), collector) })
	}
	wg.Wait()
	require.Equal(t, done, g.done)
	g.Stop()
	select {
	case <-done:
	default:
		t.Fatal("worker is still running")
	}
	g.Start(t.Context(), collector)
	require.Equal(t, done, g.done)
	var closed evidenceGC
	closed.Stop()
	closed.Start(t.Context(), collector)
	require.Nil(t, closed.done)
}
