package server

import (
	"errors"
	"sync"
	"testing"
	"time"

	companyhandler "github.com/Autumn-27/artex/api/handler/company"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestCompanyPublicationOrderedAcrossManagers(t *testing.T) {
	task := &Task{ID: "1", CompanyIDs: []int64{7, 8}}
	registry := registryForTest(map[string]*Task{"1": task}, "1")
	a, b := &Manager{taskRuntime: registry}, &Manager{taskRuntime: registry}
	entered, finish, starting := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	unblock := func() { finishOnce.Do(func() { close(finish) }) }
	t.Cleanup(unblock)
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := a.taskRegistry().CommitCompanyDeletion(7, func() (int64, error) {
			close(entered)
			<-finish
			return 0, nil
		})
		first <- err
	}()
	<-entered
	observed := make(chan []int64, 1)
	go func() {
		close(starting)
		_, err := b.taskRegistry().CommitCompanyDeletion(8, func() (int64, error) {
			observed <- task.lifecycleSnapshot().CompanyIDs
			return 0, nil
		})
		second <- err
	}()
	<-starting
	select {
	case <-observed:
		t.Fatal("second commit ran before the first publication")
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	require.Equal(t, []int64{8}, <-observed)
	require.Empty(t, task.lifecycleSnapshot().CompanyIDs)
}

func TestCompanyDeletionPublishesOnlyAfterCommit(t *testing.T) {
	task := &Task{CompanyIDs: []int64{7, 8, 7}}
	m := &Manager{taskRuntime: registryForTest(map[string]*Task{"1": task}, "")}
	failure := errors.New("commit failed")
	_, err := m.taskRegistry().CommitCompanyDeletion(7, func() (int64, error) { return 0, failure })
	require.ErrorIs(t, err, failure)
	require.Equal(t, []int64{7, 8, 7}, task.lifecycleSnapshot().CompanyIDs)
	n, err := m.taskRegistry().CommitCompanyDeletion(7, func() (int64, error) {
		// The company lock must span both the commit and the following sweep.
		require.Equal(t, []int64{7, 8, 7}, task.lifecycleSnapshot().CompanyIDs)
		return 3, nil
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, n)
	require.Equal(t, []int64{8}, task.lifecycleSnapshot().CompanyIDs)
	m.taskRegistry().LockCompanyChange()()
}

func TestCompanyRuntimeLifecycle(t *testing.T) {
	s := &Server{m: &Manager{taskRuntime: registryForTest(map[string]*Task{"1": {CompanyIDs: []int64{7, 8}}}, "")}, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := companyhandler.New(cfg)
		require.NoError(t, err)
	}
	runtime, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.m.ResolveTask("1"), runtime.Resolve("1"))
	_, err = runtime.CommitCompanyDeletion(7, func() (int64, error) { return 0, nil })
	require.NoError(t, err)
	require.Equal(t, []int64{8}, s.m.ResolveTask("1").lifecycleSnapshot().CompanyIDs)
	require.Len(t, s.m.resourceReleases, 1)
	require.NoError(t, s.m.Close())
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
