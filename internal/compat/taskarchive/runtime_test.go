package taskarchive

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRegistrationIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	wakes := 0
	b := Bindings{TaskSourcesFunc: func(string) []int64 { return []int64{7} }, NotifyWorkerFunc: func() { wakes++ }}
	_, err := Register(nil, b)
	require.Error(t, err)
	_, err = Register(cfg, Bindings{})
	require.Error(t, err)
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	copy := *cfg
	runtime, err := Get(&copy)
	require.NoError(t, err)
	require.Equal(t, []int64{7}, runtime.TaskSources("2"))
	runtime.NotifyWorker()
	require.Equal(t, 1, wakes)
	_, err = Register(cfg, b)
	require.Error(t, err)
	release()
	_, err = Get(cfg)
	require.Error(t, err)
	replacement, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(replacement)
	release()
	_, err = Get(cfg)
	require.NoError(t, err)
}

func TestConcurrentRegistration(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	b := Bindings{TaskSourcesFunc: func(string) []int64 { return nil }, NotifyWorkerFunc: func() {}}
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
