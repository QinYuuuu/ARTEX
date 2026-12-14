package server

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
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

func TestServersShareRegistryWithoutResettingSelection(t *testing.T) {
	first := newTestHandle(dto.TaskInfo{ID: "1"})
	second := taskWithLifecycleForTest(dto.TaskInfo{ID: "2"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}})
	registry := registryForTest("1", first, second)
	a := testServer(&Runtime{life: &Lifetime{}, registry: registry})
	b := testServer(&Runtime{life: &Lifetime{}, registry: registry})
	require.Same(t, first, b.taskRegistry().Resolve("active"))
	require.True(t, b.taskRegistry().SelectActive("2"))
	require.Same(t, second, a.taskRegistry().Resolve("active"))
	require.False(t, a.taskRegistry().SelectActive("unknown"))
	require.False(t, a.taskRegistry().SelectActive(""))
	require.Same(t, second, b.taskRegistry().Resolve("active"))
	a.taskRegistry().Forget("1", 1)
	require.Equal(t, []taskruntime.Handle{second}, b.taskRegistry().Ordered())
	require.Empty(t, second.SnapshotLifecycle().SourceTaskIDs)
	a.shutdownForTest()
	require.Same(t, second, b.taskRegistry().Resolve("active"), "a borrower must not reset shared task state on close")
	b.taskRegistry().Forget("2", 2)
	require.Nil(t, a.taskRegistry().Resolve("active"))
	require.NotNil(t, a.taskRegistry().Ordered(), "empty task lists remain an empty slice")
}

func TestServerConcurrentRegistryInitialization(t *testing.T) {
	var c, other = testServer(&Runtime{}), testServer(&Runtime{})
	const readers = 16
	start := make(chan struct{})
	registries := make(chan *taskruntime.Registry, readers)
	for range readers {
		go func() {
			<-start
			registries <- c.taskRegistry()
		}()
	}
	close(start)
	first := <-registries
	require.NotNil(t, first)
	for i := 1; i < readers; i++ {
		require.Same(t, first, <-registries)
	}
	require.NotSame(t, first, other.taskRegistry())
	require.NotSame(t, first, taskruntime.Get())
	require.NotNil(t, c.taskRegistry().Ordered())
	require.Empty(t, c.taskRegistry().Ordered())
}
