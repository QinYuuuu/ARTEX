package llm

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func testBindings() Bindings {
	return Bindings{
		CurrentFunc:            func() (dto.LLMConfig, bool) { return dto.LLMConfig{}, false },
		CurrentProfileNameFunc: func() string { return "" },
		InvalidateProfilesFunc: func() {}, ReapplyActiveFunc: func() {},
		ApplyConfigFunc: func(dto.LLMConfig) error { return nil }, LoadActiveFunc: func() bool { return false },
		ApplyRetryPolicyFunc: func() {}, HealthSnapshotFunc: func() map[int64]dto.LLMHealthState { return nil },
		ResetHealthFunc: func(int64) {}, PoolSettingsFunc: func() (bool, bool) { return false, false }, RestoreTasksAfterDeleteFunc: func() {},
	}
}

func TestBindingsShareOneOwnerAndReleaseSafely(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	var count atomic.Int32
	b := testBindings()
	b.ResetHealthFunc = func(int64) { count.Add(1) }
	release, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Register(cfg, b)
	require.ErrorContains(t, err, "already registered")
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { runtime, err := Get(cfg); require.NoError(t, err); runtime.ResetHealth(7) })
	}
	wg.Wait()
	require.EqualValues(t, 16, count.Load())
	release()
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	replacement, err := Register(cfg, b)
	require.NoError(t, err)
	t.Cleanup(replacement)
	release() // The old owner cannot unregister its replacement.
	_, err = Get(cfg)
	require.NoError(t, err)
	_, err = Register(&config.Config{RuntimeID: t.Name() + "/bad"}, Bindings{})
	require.ErrorContains(t, err, "incomplete")
}
