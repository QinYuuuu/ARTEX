package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestShutdownWaitsForWorkerCleanupAcrossCallers(t *testing.T) {
	var life Lifetime
	release := make(chan struct{})
	canceled := make(chan struct{})
	require.True(t, life.jobs.Go(t.Context(), "worker", func(ctx context.Context) {
		<-ctx.Done()
		close(canceled)
		<-release
	}))
	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			life.Shutdown(context.Canceled)
			done <- struct{}{}
		}()
	}
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("shutdown did not cancel the worker")
	}
	waiting := len(done) == 0
	late := life.jobs.Go(t.Context(), "late", func(context.Context) {})
	close(release)
	require.True(t, waiting, "shutdown returned before worker cleanup")
	require.False(t, late)
	for range 2 {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown did not return after worker cleanup")
		}
	}
}
