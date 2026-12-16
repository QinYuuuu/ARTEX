package startup

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/stretchr/testify/require"
)

func (app *Resources) shutdownForTest() {
	app.Cancel(agent.AbortShutdown)
	app.Close()
}

func TestResourcesFirstUseRacingWithShutdown(t *testing.T) {
	var app Resources
	var callers sync.WaitGroup
	start := make(chan struct{})
	callers.Go(func() {
		<-start
		app.shutdownForTest()
	})
	for range 16 {
		callers.Go(func() {
			<-start
			ctx, finish, ok := app.userGroup().Begin(t.Context())
			if !ok {
				return
			}
			defer finish()
			select {
			case <-ctx.Done():
				if cause := context.Cause(ctx); !errors.Is(cause, agent.AbortShutdown) {
					t.Errorf("unexpected cancellation cause %v", cause)
				}
			case <-time.After(3 * time.Second):
				t.Error("shutdown missed a user admitted during first use")
			}
		})
	}
	close(start)
	callers.Wait()
	_, _, ok := app.userGroup().Begin(t.Context())
	require.False(t, ok)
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
	s := testAssembly(&Setup{life: &app})
	s.bindForTest(t)
	engine := s.scheduler.Engine()
	cleaning, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	ctx, endTurn, ok := engine.BeginTurn(context.Background())
	require.True(t, ok)
	go func() {
		defer endTurn()
		<-ctx.Done()
		if code, _, _, ok := agent.AbortReason(ctx); !ok || code != "shutdown" {
			t.Errorf("task cancellation cause = %v", context.Cause(ctx))
		}
		close(cleaning)
		<-release
	}()
	userCtx, finish, ok := app.userGroup().Begin(context.Background())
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
	_, _, ok = engine.BeginTurn(context.Background())
	require.False(t, ok, "shutdown must reject late task turns")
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
	user, finish, ok := app.userGroup().Begin(t.Context())
	require.True(t, ok)
	worker, complete, ok := app.userGroup().Begin(t.Context())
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
	_, _, admitted := app.userGroup().Begin(t.Context())
	require.False(t, admitted)
	require.Empty(t, app.bindings)
}
