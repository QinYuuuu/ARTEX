package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/tests"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/trafficruntime"
	"github.com/stretchr/testify/require"
)

func TestLifetimeJoinsBusinessUsersAndTaskRoutinesBeforeRelease(t *testing.T) {
	var app Lifetime
	s := &Server{life: &app}
	e := s.buildEngine()
	rt := e.registerTaskRoutines(context.Background(), "1", 1)
	require.NotNil(t, rt)
	cleaning, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	runTaskRoutine(rt, func(ctx context.Context) {
		<-ctx.Done()
		if code, _, _, ok := agent.AbortReason(ctx); !ok || code != "shutdown" {
			t.Errorf("task cancellation cause = %v", context.Cause(ctx))
		}
		close(cleaning)
		<-release
	})
	userCtx, finish, ok := app.users.Begin(context.Background())
	require.True(t, ok)
	t.Cleanup(finish)
	resourcesReleased := make(chan struct{})
	app.releases = append(app.releases, func() { close(resourcesReleased) })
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
	require.Nil(t, e.registerTaskRoutines(context.Background(), "2", 1), "shutdown must reject late task registration")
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
	app.releases = []func(){func() { record("bindings") }}
	app.releaseResources = func() { record("resources") }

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
	s := &Server{life: &app}
	_, err := s.bindRuntime()
	require.ErrorContains(t, err, "closed")
	finish()
	for range 2 {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown deadlocked with worker cleanup")
		}
	}
	require.Equal(t, []string{"worker", "models", "bindings", "resources"}, order)
	require.False(t, app.cron.Go(t.Context(), "late", func(context.Context) {}))
	require.Empty(t, app.releases)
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
	require.Nil(t, app.releaseResources)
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
			results <- (&Server{life: &app}).initRuntimeResources(cfg)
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
	s := &Server{life: &app}
	cfg := &appconfig.Config{DataDir: t.TempDir()}
	done := make(chan error, 1)
	go func() { done <- s.initRuntimeResources(cfg) }()
	stopped := make(chan struct{})
	go func() {
		app.Shutdown(agent.AbortShutdown)
		close(stopped)
	}()
	err := <-done
	<-stopped
	if err == nil {
		_, lookupErr := trafficruntime.Lookup(s.resourceConfig)
		require.Error(t, lookupErr, "shutdown must release the startup binding")
	} else {
		require.ErrorContains(t, err, "closed")
	}
	require.Nil(t, app.releaseResources)
	require.Nil(t, app.closeModels)
	require.ErrorContains(t, (&Server{life: &app}).initRuntimeResources(cfg), "closed")
}

func TestLifetimeCanRetryFailedResourceInitialization(t *testing.T) {
	var app Lifetime
	defer app.Shutdown(agent.AbortShutdown)
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	first := &Server{life: &app}
	require.Error(t, first.initRuntimeResources(&appconfig.Config{DataDir: path}))
	require.Nil(t, app.releaseResources)
	require.Nil(t, app.closeModels)

	retry := &Server{life: &app}
	require.NoError(t, retry.initRuntimeResources(&appconfig.Config{DataDir: t.TempDir()}))
	_, err := trafficruntime.Lookup(retry.resourceConfig)
	require.NoError(t, err)
	app.Shutdown(agent.AbortShutdown)
	_, err = trafficruntime.Lookup(retry.resourceConfig)
	require.Error(t, err)
}

func TestRuntimeResourcesDoNotInitializeDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	var app Lifetime
	s := &Server{life: &app}
	require.NoError(t, s.initRuntimeResources(&appconfig.Config{DataDir: t.TempDir()}))
	t.Cleanup(func() { app.Shutdown(agent.AbortShutdown) })
	require.Nil(t, db.GetDB(), "constructing runtime resources must not initialize the database")
	require.Same(t, taskruntime.Get(), s.taskRegistry())
}

func TestRuntimeBorrowsSharedDatabase(t *testing.T) {
	config := tests.StartPostgres(t)
	t.Setenv("ARTEX_PG_DSN", config.DSN)
	t.Cleanup(func() { require.NoError(t, db.CloseDB()) })
	require.NoError(t, db.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	var app Lifetime
	t.Cleanup(func() { app.Shutdown(agent.AbortShutdown) })
	pending, err := New(t.Context(), &app, &appconfig.Config{DataDir: t.TempDir(), SkillDir: t.TempDir()})
	require.ErrorIs(t, err, db.ErrDBUninitialized)
	require.Nil(t, pending)
	require.NoError(t, db.MigrateDB(t.Context()))
	pg := db.GetDB()
	s := &Server{life: &app, pg: pg, assets: pg.Assets(), taskStore: db.NewTaskStoreWithDB(pg), registry: taskruntime.Get()}
	require.NoError(t, s.initRuntimeResources(&appconfig.Config{DataDir: t.TempDir()}))
	require.Same(t, &app, s.life)
	require.Same(t, pg, s.pg)
	require.Same(t, taskruntime.Get(), s.taskRegistry())
	other := &Server{life: &app, pg: pg}
	require.ErrorContains(t, other.initRuntimeResources(&appconfig.Config{DataDir: t.TempDir()}), "already in use")
	s.ctx = t.Context()
	_, err = s.bindRuntime()
	require.NoError(t, err)
	app.Shutdown(agent.AbortShutdown)
	require.Same(t, pg, db.GetDB())
	require.NoError(t, pg.PingContext(t.Context()), "application shutdown must leave the shared pool open")
	require.NoError(t, db.CloseDB())
	require.Nil(t, db.GetDB())
	require.Error(t, pg.PingContext(t.Context()))
}

func TestInitializationFailureLeavesBorrowedDatabaseOpen(t *testing.T) {
	pg := tests.InitTestDB(t)
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	var app Lifetime
	s := &Server{life: &app, pg: pg, taskStore: db.NewTaskStoreWithDB(pg), registry: registryForTest(nil, "")}
	require.Error(t, s.initRuntimeResources(&appconfig.Config{DataDir: path}))
	require.NoError(t, pg.PingContext(t.Context()))
}

func TestTaskLifecycleSnapshotCopiesContextSlices(t *testing.T) {
	task := &Task{
		Status:        "running",
		SourceTaskIDs: []int64{11, 12},
		CompanyIDs:    []int64{21, 22},
	}

	snapshot := task.lifecycleSnapshot()
	snapshot.SourceTaskIDs[0] = 99
	snapshot.CompanyIDs[0] = 98

	fresh := task.lifecycleSnapshot()
	if got := fresh.SourceTaskIDs[0]; got != 11 {
		t.Fatalf("snapshot source IDs alias task storage: got %d", got)
	}
	if got := fresh.CompanyIDs[0]; got != 21 {
		t.Fatalf("snapshot company IDs alias task storage: got %d", got)
	}

	sources := []int64{31, 32}
	companies := []int64{41, 42}
	task.updateLifecycle(func(state *taskLifecycleState) {
		state.SourceTaskIDs = sources
		state.CompanyIDs = companies
	})
	sources[0] = 97
	companies[0] = 96

	fresh = task.lifecycleSnapshot()
	if got := fresh.SourceTaskIDs[0]; got != 31 {
		t.Fatalf("lifecycle update retained caller source slice: got %d", got)
	}
	if got := fresh.CompanyIDs[0]; got != 41 {
		t.Fatalf("lifecycle update retained caller company slice: got %d", got)
	}
}

func TestTaskLifecycleSnapshotConcurrentConsistency(t *testing.T) {
	task := &Task{}
	writeState := func(generation int64, queued bool) {
		task.updateLifecycle(func(state *taskLifecycleState) {
			state.Status = map[bool]string{true: "queued", false: "paused"}[queued]
			state.Queued = queued
			state.Paused = !queued
			state.QueuedAt = generation
			state.QueueMode = map[bool]string{true: "resume", false: "bootstrap"}[queued]
			state.CompletedAt = generation
			state.FirstRunAt = generation
			state.DeadlineAt = generation
			state.SourceTaskIDs = []int64{generation, generation + 1}
			state.CompanyIDs = []int64{generation, generation + 1}
		})
	}
	writeState(1, true)

	var wg sync.WaitGroup
	for writer := 0; writer < 4; writer++ {
		writer := writer
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 1; i <= 1000; i++ {
				generation := int64(writer*1000 + i)
				writeState(generation, generation%2 == 0)
			}
		}()
	}

	errCh := make(chan error, 4)
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				state := task.lifecycleSnapshot()
				if state.Queued == state.Paused {
					errCh <- fmt.Errorf("queued=%v paused=%v", state.Queued, state.Paused)
					return
				}
				wantStatus := map[bool]string{true: "queued", false: "paused"}[state.Queued]
				wantMode := map[bool]string{true: "resume", false: "bootstrap"}[state.Queued]
				if state.Status != wantStatus || state.QueueMode != wantMode {
					errCh <- fmt.Errorf("inconsistent status/mode: %+v", state)
					return
				}
				generation := state.QueuedAt
				if state.CompletedAt != generation || state.FirstRunAt != generation || state.DeadlineAt != generation ||
					len(state.SourceTaskIDs) != 2 || len(state.CompanyIDs) != 2 ||
					state.SourceTaskIDs[0] != generation || state.CompanyIDs[0] != generation {
					errCh <- fmt.Errorf("mixed lifecycle snapshot: %+v", state)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}
