package server

import (
	"errors"
	"testing"

	companyhandler "github.com/Autumn-27/artex/api/handler/company"
	legacy "github.com/Autumn-27/artex/internal/compat/company"
	"github.com/stretchr/testify/require"
)

func TestCompanyDeletionPublishesOnlyAfterCommit(t *testing.T) {
	task := &Task{CompanyIDs: []int64{7, 8, 7}}
	m := &Manager{tasks: map[string]*Task{"1": task}}
	failure := errors.New("commit failed")
	_, err := m.commitCompanyDeletion(7, func() (int64, error) { return 0, failure })
	require.ErrorIs(t, err, failure)
	require.Equal(t, []int64{7, 8, 7}, task.lifecycleSnapshot().CompanyIDs)
	n, err := m.commitCompanyDeletion(7, func() (int64, error) {
		// The company lock must span both the commit and the following sweep.
		if m.companyMu.TryLock() {
			m.companyMu.Unlock()
			t.Fatal("company lock not held")
		}
		require.Equal(t, []int64{7, 8, 7}, task.lifecycleSnapshot().CompanyIDs)
		return 3, nil
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, n)
	require.Equal(t, []int64{8}, task.lifecycleSnapshot().CompanyIDs)
	require.True(t, m.companyMu.TryLock())
	m.companyMu.Unlock()
}

func TestCompanyRuntimeLifecycle(t *testing.T) {
	s := &Server{m: &Manager{tasks: map[string]*Task{"1": {CompanyIDs: []int64{7, 8}}}}, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := companyhandler.New(cfg)
		require.NoError(t, err)
	}
	runtime, err := legacy.Get(cfg)
	require.NoError(t, err)
	_, err = runtime.CommitDeletion(7, func() (int64, error) { return 0, nil })
	require.NoError(t, err)
	require.Equal(t, []int64{8}, s.m.tasks["1"].lifecycleSnapshot().CompanyIDs)
	require.Len(t, s.m.sideRequestReleases, 1)
	require.NoError(t, s.m.Close())
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
}
