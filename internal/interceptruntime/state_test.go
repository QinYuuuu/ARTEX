package interceptruntime

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestRegistrationSharesStateAndReleasesOnlyOwnBinding(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := Register(cfg)
	require.NoError(t, err)
	defer release()
	state, err := Get(cfg)
	require.NoError(t, err)
	alias := &config.Config{RuntimeID: t.Name() + "/http"}
	unbind, err := Bind(alias, state)
	require.NoError(t, err)
	defer unbind()
	again, err := Get(alias)
	require.NoError(t, err)
	require.Same(t, state, again)
	ch := state.AddPending(7)
	_, err = Register(cfg)
	require.Error(t, err)
	again.ResolvePending(7, true)
	require.True(t, <-ch)
	unbind()
	_, err = Get(alias)
	require.Error(t, err)
	_, err = Get(cfg)
	require.NoError(t, err)
	release()
	replacement, err := Register(cfg)
	require.NoError(t, err)
	defer replacement()
	release()
	current, err := Get(cfg)
	require.NoError(t, err)
	require.NotSame(t, state, current)
	_, err = Register(nil)
	require.Error(t, err)
	_, err = Bind(alias, nil)
	require.Error(t, err)
}
func TestCacheLoadsOnceAndInvalidatesTogether(t *testing.T) {
	state := &State{}
	var loads atomic.Int32
	load := func() ([]CompiledRule, map[string]bool, error) {
		loads.Add(1)
		return []CompiledRule{{InterceptRule: dto.InterceptRule{ID: 1}}}, map[string]bool{"Read": true}, nil
	}
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			require.True(t, state.ToolEnabled("Read", load))
			rules, err := state.Rules(load)
			require.NoError(t, err)
			require.Len(t, rules, 1)
		})
	}
	group.Wait()
	require.Equal(t, int32(1), loads.Load())
	state.Invalidate()
	_, err := state.Rules(load)
	require.NoError(t, err)
	require.True(t, state.ToolEnabled("Read", load))
	require.Equal(t, int32(2), loads.Load())
}
func TestPendingResolveAndRemoveRace(t *testing.T) {
	state := &State{}
	for id := int64(1); id <= 100; id++ {
		ch := state.AddPending(id)
		var group sync.WaitGroup
		group.Go(func() { state.ResolvePending(id, true) })
		group.Go(func() { state.ResolvePending(id, false) })
		group.Go(func() { state.RemovePending(id) })
		group.Wait()
		require.Empty(t, state.pending)
		select {
		case <-ch:
		default:
		}
		select {
		case <-ch:
			t.Fatal("duplicate decision delivery")
		default:
		}
	}
}
