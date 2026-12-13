package server

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/config"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestRuntimeReleasesUnwindSuccessfulBindings(t *testing.T) {
	var releases runtimeReleases
	var order []string
	require.NoError(t, releases.add(func() { order = append(order, "first") }, nil))
	require.NoError(t, releases.add(func() { order = append(order, "second") }, nil))
	failure := errors.New("registration failed")
	require.ErrorIs(t, releases.add(nil, failure), failure)
	require.Empty(t, order)
	releases.release()
	require.Equal(t, []string{"second", "first"}, order)
}

func TestConcurrentRuntimeBindingHasOneOwner(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}, ctx: t.Context()})
	t.Cleanup(s.shutdownForTest)
	type result struct {
		cfg *config.Config
		err error
	}
	const callers = 8
	start := make(chan struct{})
	results := make(chan result, callers)
	for range callers {
		go func() {
			<-start
			cfg, err := s.bindRuntime()
			results <- result{cfg, err}
		}()
	}
	close(start)
	first := <-results
	require.NoError(t, first.err)
	for i := 1; i < callers; i++ {
		next := <-results
		require.NoError(t, next.err)
		require.Same(t, first.cfg, next.cfg)
	}
	require.Len(t, s.life.releases, 1)
	_, err := taskruntime.Lookup(first.cfg)
	require.NoError(t, err)
	s.shutdownForTest()
	_, err = taskruntime.Lookup(first.cfg)
	require.Error(t, err)
}
