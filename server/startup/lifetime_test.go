package startup

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func (app *Resources) shutdownForTest() {
	app.Cancel(agent.AbortShutdown)
	app.Close()
}

func TestRuntimeReleasesUnwindSuccessfulBindings(t *testing.T) {
	var releases runtimeReleases
	var order []string
	require.NoError(t, releases.add(func() { order = append(order, "first") }, nil))
	require.NoError(t, releases.add(func() { order = append(order, "second") }, nil))
	failure := errors.New("registration failed")
	require.ErrorIs(t, releases.add(nil, failure), failure)
	require.Empty(t, order)
	releases.release()
	require.Equal(t, []string{"second", "first"}, order)
}

func TestResourcesJoinUsersBeforeRelease(t *testing.T) {
	var app Resources
	s := testTaskAssembly(t, &Setup{life: &app})
	e := s.scheduler.Runs
	task := newTestHandle(dto.TaskInfo{ID: "1"})
	cleaning, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	require.True(t, e.StartLoops(context.Background(), task, nil, func(ctx context.Context) {
		<-ctx.Done()
		if code, _, _, ok := agent.AbortReason(ctx); !ok || code != "shutdown" {
			t.Errorf("task cancellation cause = %v", context.Cause(ctx))
		}
		close(cleaning)
		<-release
	}))
	userCtx, finish, ok := app.users.Begin(context.Background())
	require.True(t, ok)
	t.Cleanup(finish)
	resourcesReleased := make(chan struct{})
	app.bindings = append(app.bindings, func() { close(resourcesReleased) })
	done := make(chan struct{})
	go func() { app.shutdownForTest(); close(done) }()
	select {
	case <-cleaning:
	case <-time.After(3 * time.Second):
		t.Fatal("task was not canceled")
	}
	select {
	case <-userCtx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("business user was not canceled")
	}
	require.False(t, e.StartLoops(context.Background(), newTestHandle(dto.TaskInfo{ID: "2"}), nil, func(context.Context) {}), "shutdown must reject late task registration")
	finish()
	select {
	case <-resourcesReleased:
		t.Fatal("resources released before task cleanup")
	default:
	}
	unblock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown failed to join task routines")
	}
	select {
	case <-resourcesReleased:
	default:
		t.Fatal("resources were not released")
	}
}

func TestResourcesShutdownOrderAndConcurrentCallers(t *testing.T) {
	var app Resources
	var order []string
	record := func(step string) {
		// Both workers and release callbacks must be able to take this lock.
		app.mu.Lock()
		defer app.mu.Unlock()
		order = append(order, step)
	}
	user, finish, ok := app.users.Begin(t.Context())
	require.True(t, ok)
	worker, complete, ok := app.users.Begin(t.Context())
	require.True(t, ok)
	go func() {
		defer complete()
		<-worker.Done()
		<-user.Done()
		record("worker")
	}()
	app.closeModels = func() { record("models") }
	app.bindings = runtimeReleases{func() { record("bindings") }, func() { record("flush") }}
	app.resources = runtimeReleases{func() { record("intercept") }, func() { record("traffic") }}

	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			app.shutdownForTest()
			done <- struct{}{}
		}()
	}
	select {
	case <-user.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not signal users")
	}
	require.ErrorIs(t, context.Cause(user), agent.AbortShutdown)
	s := testAssembly(&Setup{life: &app})
	err := (&runtimeBindings{ctx: t.Context()}).bind(s)
	require.ErrorContains(t, err, "closed")
	finish()
	for range 2 {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown deadlocked with worker cleanup")
		}
	}
	require.Equal(t, []string{"worker", "models", "flush", "bindings", "traffic", "intercept"}, order)
	_, _, admitted := app.users.Begin(t.Context())
	require.False(t, admitted)
	require.Empty(t, app.bindings)
}
