package database

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestConnectionIdentityAndRelease(t *testing.T) {
	first := &config.Config{RuntimeID: t.Name() + "/first"}
	second := &config.Config{RuntimeID: t.Name() + "/second"}
	pg := &db.DB{}
	release, err := Register(first, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	releaseSecond, err := Register(second, nil)
	require.NoError(t, err)
	t.Cleanup(releaseSecond)
	copy := *first
	got, err := Get(&copy)
	require.NoError(t, err)
	require.Same(t, pg, got)
	_, err = Register(first, &db.DB{})
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Get(first)
	require.ErrorContains(t, err, "not initialized")
	got, err = Get(second)
	require.NoError(t, err)
	require.Nil(t, got)

	// Releasing an old owner must not remove a later binding for the same ID.
	replacement := &db.DB{}
	releaseNew, err := Register(first, replacement)
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	got, err = Get(first)
	require.NoError(t, err)
	require.Same(t, replacement, got)
}

func TestConnectionRequiresRegistration(t *testing.T) {
	for _, cfg := range []*config.Config{nil, {}} {
		_, err := Register(cfg, nil)
		require.Error(t, err)
		_, err = Get(cfg)
		require.Error(t, err)
	}
	_, err := Get(&config.Config{RuntimeID: t.Name()})
	require.ErrorContains(t, err, "not initialized")
}

func TestConcurrentRegistration(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			release, err := Register(cfg, nil)
			if err == nil {
				winners.Add(1)
				t.Cleanup(release)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, winners.Load())
}
