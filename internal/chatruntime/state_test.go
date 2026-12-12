package chatruntime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestCancelKeepsBusyUntilFinishAndPreservesCause(t *testing.T) {
	var state State
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("stopped")
	require.False(t, state.Busy("7"))
	require.False(t, state.Cancel("7", cause))
	require.NoError(t, state.WithLock(func(v *Locked) error {
		require.False(t, v.Busy("7"))
		v.Start("7", cancel)
		require.True(t, v.Busy("7"))
		return nil
	}))
	require.True(t, state.Cancel("7", cause))
	require.ErrorIs(t, context.Cause(ctx), cause)
	require.True(t, state.Busy("7"))
	require.False(t, state.Busy("8"))
	state.Finish("7", cancel, errors.New("finished"))
	require.False(t, state.Busy("7"))
	require.False(t, state.Cancel("7", cause))
	require.ErrorIs(t, context.Cause(ctx), cause)
}

func TestUploadTokensAreIndependentAndReleaseOnlyOnce(t *testing.T) {
	var state State
	var first, second atomic.Int32
	id := state.HoldUpload(func() {
		// The release may acquire other runtime locks or inspect chat state.
		state.Busy("7")
		first.Add(1)
	})
	other := state.HoldUpload(func() { second.Add(1) })
	require.NotEqual(t, id, other)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { state.FinishUpload(id) })
	}
	wg.Wait()
	require.EqualValues(t, 1, first.Load())
	require.Zero(t, second.Load())
	state.FinishUpload("")
	state.FinishUpload("unknown")
	state.FinishUpload(other)
	require.EqualValues(t, 1, second.Load())
}

func TestBindingsIsolationAndRelease(t *testing.T) {
	first, second := &config.Config{RuntimeID: t.Name() + "/first"}, &config.Config{RuntimeID: t.Name() + "/second"}
	execution := stubExecution{}
	for _, cfg := range []*config.Config{nil, {}} {
		_, err := Lookup(cfg)
		require.Error(t, err)
		_, err = Bind(cfg, &State{}, execution)
		require.Error(t, err)
	}
	_, err := Bind(first, nil, execution)
	require.Error(t, err)
	_, err = Bind(first, &State{}, nil)
	require.Error(t, err)
	one, two := &State{}, &State{}
	release, err := Bind(first, one, execution)
	require.NoError(t, err)
	t.Cleanup(release)
	releaseTwo, err := Bind(second, two, execution)
	require.NoError(t, err)
	t.Cleanup(releaseTwo)
	for cfg, want := range map[*config.Config]*State{first: one, second: two} {
		copy := *cfg
		got, err := Lookup(&copy)
		require.NoError(t, err)
		require.Same(t, want, got)
		gotExecution, err := LookupExecution(&copy)
		require.NoError(t, err)
		require.Equal(t, execution, gotExecution)
	}
	_, err = Bind(first, two, execution)
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Lookup(first)
	require.ErrorContains(t, err, "not initialized")
	_, err = LookupExecution(first)
	require.ErrorContains(t, err, "not initialized")
	rebind, err := Bind(first, one, execution)
	require.NoError(t, err)
	t.Cleanup(rebind)
	release()
	got, err := Lookup(first)
	require.NoError(t, err)
	require.Same(t, one, got)
}

func TestBindingsConcurrentRegistration(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	execution := stubExecution{}
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			release, err := Bind(cfg, &State{}, execution)
			if err == nil {
				winners.Add(1)
				t.Cleanup(release)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, winners.Load())
}

type stubExecution struct{}

func (stubExecution) BeginTurn() (context.Context, func(), bool) {
	return context.Background(), func() {}, true
}
func (stubExecution) MainSegment(string) int                  { return 0 }
func (stubExecution) EmitActivity(string, Activity)           {}
func (stubExecution) MainAgent(string) (Sender, bool)         { return nil, false }
func (stubExecution) Fallback(string, string) (string, error) { return "", nil }
