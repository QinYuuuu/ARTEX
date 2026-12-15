package server

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	"github.com/stretchr/testify/require"
)

func TestLifetimeJoinsBusinessUsersAndTaskRoutinesBeforeRelease(t *testing.T) {
	var app Lifetime
	s := testTaskServer(t, &Runtime{life: &app})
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
	go func() { app.Shutdown(agent.AbortShutdown); close(done) }()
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

func TestLifetimeShutdownOrderAndConcurrentCallers(t *testing.T) {
	var app Lifetime
	var order []string
	record := func(step string) {
		// Both workers and release callbacks must be able to take this lock.
		app.mu.Lock()
		defer app.mu.Unlock()
		order = append(order, step)
	}
	user, finish, ok := app.users.Begin(t.Context())
	require.True(t, ok)
	require.True(t, app.cron.Go(t.Context(), "fixture", func(ctx context.Context) {
		<-ctx.Done()
		<-user.Done()
		record("worker")
	}))
	app.closeModels = func() { record("models") }
	app.bindings = runtimeReleases{func() { record("bindings") }, func() { record("flush") }}
	app.resources = runtimeReleases{func() { record("intercept") }, func() { record("traffic") }}

	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			app.Shutdown(agent.AbortShutdown)
			done <- struct{}{}
		}()
	}
	select {
	case <-user.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not signal users")
	}
	require.ErrorIs(t, context.Cause(user), agent.AbortShutdown)
	s := testServer(&Runtime{life: &app})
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
	require.False(t, app.cron.Go(t.Context(), "late", func(context.Context) {}))
	require.Empty(t, app.bindings)
}

func TestNewRequiresInitializedDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	var app Lifetime
	defer app.Shutdown(agent.AbortShutdown)
	dir := filepath.Join(t.TempDir(), "data")
	s, err := New(t.Context(), &app, &appconfig.Config{DataDir: dir, SkillDir: t.TempDir()})
	require.ErrorIs(t, err, db.ErrDBUninitialized)
	require.Nil(t, s)
	require.Nil(t, db.GetDB())
	require.NoDirExists(t, dir)
	require.Nil(t, app.resources)
}

func TestLifetimeOnlyOneResourceOwner(t *testing.T) {
	var app Lifetime
	defer app.Shutdown(agent.AbortShutdown)
	cfg := &appconfig.Config{DataDir: t.TempDir()}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- (testServer(&Runtime{life: &app})).initForTest(cfg)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorContains(t, second, "already in use")
}

func TestLifetimeShutdownDuringResourceInitialization(t *testing.T) {
	var app Lifetime
	s := testServer(&Runtime{life: &app})
	cfg := &appconfig.Config{DataDir: t.TempDir()}
	done := make(chan error, 1)
	go func() { done <- s.initForTest(cfg) }()
	stopped := make(chan struct{})
	go func() {
		app.Shutdown(agent.AbortShutdown)
		close(stopped)
	}()
	err := <-done
	<-stopped
	if err == nil {
		_, lookupErr := trafficruntime.Lookup(s.runtimeConfig)
		require.Error(t, lookupErr, "shutdown must release the startup binding")
	} else {
		require.ErrorContains(t, err, "closed")
	}
	require.Nil(t, app.resources)
	require.Nil(t, app.closeModels)
	require.ErrorContains(t, (testServer(&Runtime{life: &app})).initForTest(cfg), "closed")
}

func TestLifetimeCanRetryFailedResourceInitialization(t *testing.T) {
	var app Lifetime
	defer app.Shutdown(agent.AbortShutdown)
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	first := testServer(&Runtime{life: &app})
	require.Error(t, first.initForTest(&appconfig.Config{DataDir: path}))
	require.Nil(t, app.resources)
	require.Nil(t, app.closeModels)

	retry := testServer(&Runtime{life: &app})
	require.NoError(t, retry.initForTest(&appconfig.Config{DataDir: t.TempDir()}))
	_, err := trafficruntime.Lookup(retry.runtimeConfig)
	require.NoError(t, err)
	app.Shutdown(agent.AbortShutdown)
	_, err = trafficruntime.Lookup(retry.runtimeConfig)
	require.Error(t, err)
}

func TestRuntimeResourcesDoNotInitializeDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	var app Lifetime
	s := testServer(&Runtime{life: &app, registry: taskruntime.Get()})
	require.NoError(t, s.initForTest(&appconfig.Config{DataDir: t.TempDir()}))
	t.Cleanup(func() { app.Shutdown(agent.AbortShutdown) })
	require.Nil(t, db.GetDB(), "constructing runtime resources must not initialize the database")
	require.Same(t, taskruntime.Get(), s.registry)
}
