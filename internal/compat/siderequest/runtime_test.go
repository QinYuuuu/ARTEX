package siderequest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func testBindings(marker string) Bindings {
	return Bindings{
		PrepareRequest: func(context.Context, dto.SideRequestParentRef, bool) (dto.SideRequestContext, error) {
			return dto.SideRequestContext{}, nil
		},
		ReadHistory: func(context.Context, dto.SideRequestContext, int64) (dto.SideRequestHistory, error) {
			return dto.SideRequestHistory{}, nil
		},
		SubmitRequest: func(context.Context, dto.SideRequestContext, dto.SideRequestInput) (dto.SideRequestSubmission, error) {
			return dto.SideRequestSubmission{}, nil
		},
		ClearHistory: func(context.Context, dto.SideQuestionParent) error { return nil },
		ReadRequest: func(context.Context, string) (*dto.SideRequest, error) {
			return &dto.SideRequest{ID: marker}, nil
		},
		CancelRequest: func(context.Context, string) error { return nil },
	}
}

func TestRuntimeIsolationAndRelease(t *testing.T) {
	r := &runtimeRegistry{entries: make(map[string]*runtimeEntry)}
	first := &config.Config{RuntimeID: "first"}
	second := &config.Config{RuntimeID: "second"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	releaseFirst, err := r.register(first, ctx, testBindings("one"))
	require.NoError(t, err)
	defer releaseFirst()
	releaseSecond, err := r.register(second, t.Context(), testBindings("two"))
	require.NoError(t, err)
	defer releaseSecond()

	_, err = r.register(first, t.Context(), testBindings("replacement"))
	require.ErrorContains(t, err, "already registered")
	for cfg, want := range map[*config.Config]string{first: "one", second: "two"} {
		// Copying configuration does not create a separate runtime.
		copy := *cfg
		entry, err := r.lookup(&copy)
		require.NoError(t, err)
		got, err := entry.requests.Request(t.Context(), "ignored")
		require.NoError(t, err)
		require.Equal(t, want, got.ID)
	}
	cancel()
	entry, err := r.lookup(first)
	require.NoError(t, err)
	require.ErrorIs(t, entry.ctx.Err(), context.Canceled)
	releaseFirst()
	_, err = r.lookup(first)
	require.ErrorContains(t, err, "not initialized")
	_, err = r.lookup(second)
	require.NoError(t, err)

	// Cleanup from a previous owner must not delete a later registration.
	releaseNew, err := r.register(first, t.Context(), testBindings("new"))
	require.NoError(t, err)
	defer releaseNew()
	releaseFirst()
	_, err = r.lookup(first)
	require.NoError(t, err)
}

func TestConcurrentRegistrationPublishesOnlyOnce(t *testing.T) {
	r := &runtimeRegistry{entries: make(map[string]*runtimeEntry)}
	cfg := &config.Config{RuntimeID: "shared"}
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			release, err := r.register(cfg, t.Context(), testBindings("one"))
			if err == nil {
				winners.Add(1)
				t.Cleanup(release)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, winners.Load())
	for range 16 {
		wg.Go(func() {
			_, err := r.lookup(cfg)
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestRuntimeRequiresExplicitInitialization(t *testing.T) {
	r := &runtimeRegistry{entries: make(map[string]*runtimeEntry)}
	for _, cfg := range []*config.Config{nil, {}, {RuntimeID: "missing"}} {
		_, err := r.lookup(cfg)
		require.Error(t, err)
	}
	cfg := &config.Config{RuntimeID: "new"}
	_, err := r.register(cfg, nil, testBindings("one"))
	require.Error(t, err)
	_, err = r.register(cfg, t.Context(), Bindings{})
	require.Error(t, err)
	// A failed initialization does not reserve the ID or prevent retry.
	release, err := r.register(cfg, t.Context(), testBindings("one"))
	require.NoError(t, err)
	defer release()
}
