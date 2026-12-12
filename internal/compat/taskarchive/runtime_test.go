package taskarchive

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func workerBindings() Bindings {
	return Bindings{
		BeginArchiveFunc:     func(id string) bool { return id == "42" },
		AbortArchiveFunc:     func(string) {},
		DrainArchiveFunc:     func(context.Context, string) error { return nil },
		ForgetTaskFunc:       func(string, int64) {},
		LoadRestoredTaskFunc: func(int64) {},
	}
}

func TestRegistrationIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := workerBindings()
	_, err := Register(nil, b)
	require.Error(t, err)
	_, err = Register(cfg, Bindings{})
	require.Error(t, err)
	_, err = GetWorker(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	runtime, err := GetWorker(&copy)
	require.NoError(t, err)
	require.True(t, runtime.BeginArchive("42"))
	_, err = Register(cfg, b)
	require.Error(t, err)
	release()
	_, err = GetWorker(cfg)
	require.Error(t, err)
	replacement, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(replacement)
	release()
	_, err = GetWorker(cfg)
	require.NoError(t, err)
}

func TestConcurrentRegistration(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := workerBindings()
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			release, err := Register(cfg, b)
			if err == nil {
				winners.Add(1)
				t.Cleanup(release)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, winners.Load())
}
