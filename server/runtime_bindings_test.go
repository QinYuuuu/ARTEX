package server

import (
	"errors"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/Autumn-27/artex/internal/interceptruntime"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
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
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	require.NoError(t, s.initForTest(&config.Config{DataDir: t.TempDir()}))
	b := &runtimeBindings{ctx: t.Context()}
	type result struct {
		registry *taskruntime.Registry
		err      error
	}
	const callers = 8
	start := make(chan struct{})
	results := make(chan result, callers)
	for range callers {
		go func() {
			<-start
			if err := b.bind(s); err != nil {
				results <- result{err: err}
				return
			}
			registry, err := taskruntime.Lookup(s.runtimeConfig)
			results <- result{registry, err}
		}()
	}
	close(start)
	first := <-results
	require.NoError(t, first.err)
	for i := 1; i < callers; i++ {
		next := <-results
		require.NoError(t, next.err)
		require.Same(t, first.registry, next.registry)
	}
	require.NotEmpty(t, s.life.bindings)
	require.NotNil(t, first.registry)
	s.shutdownForTest()
	_, err := taskruntime.Lookup(s.runtimeConfig)
	require.Error(t, err)
}

func TestServersShareRegistryWithoutResettingSelection(t *testing.T) {
	first := newTestHandle(dto.TaskInfo{ID: "1"})
	second := taskWithLifecycleForTest(dto.TaskInfo{ID: "2"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}})
	registry := registryForTest("1", first, second)
	a := testServer(&Runtime{life: &Lifetime{}, registry: registry})
	b := testServer(&Runtime{life: &Lifetime{}, registry: registry})
	require.Same(t, first, b.registry.Resolve("active"))
	require.True(t, b.registry.SelectActive("2"))
	require.Same(t, second, a.registry.Resolve("active"))
	require.False(t, a.registry.SelectActive("unknown"))
	require.False(t, a.registry.SelectActive(""))
	require.Same(t, second, b.registry.Resolve("active"))
	a.registry.Forget("1", 1)
	require.Equal(t, []taskruntime.Handle{second}, b.registry.Ordered())
	require.Empty(t, second.SnapshotLifecycle().SourceTaskIDs)
	a.shutdownForTest()
	require.Same(t, second, b.registry.Resolve("active"), "a borrower must not reset shared task state on close")
	b.registry.Forget("2", 2)
	require.Nil(t, a.registry.Resolve("active"))
	require.NotNil(t, a.registry.Ordered(), "empty task lists remain an empty slice")
}

func TestBindingFailureUnwindsOnlyItsOwnRegistrations(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	require.NoError(t, s.initForTest(&config.Config{DataDir: t.TempDir()}))
	cfg := s.runtimeConfig
	other := &llmruntime.Runtime{}
	other.Initialize()
	t.Cleanup(other.Close)
	release, err := llmruntime.Bind(cfg, other)
	require.NoError(t, err)
	t.Cleanup(release)

	b := &runtimeBindings{ctx: t.Context()}
	require.ErrorContains(t, b.bind(s), "model runtime is already registered")
	require.Empty(t, s.life.bindings)
	require.Nil(t, b.agents.Runtime)
	_, err = taskruntime.Lookup(cfg)
	require.Error(t, err)
	_, err = chatruntime.Lookup(cfg)
	require.Error(t, err)
	_, err = sideruntime.Lookup(cfg)
	require.Error(t, err)
	_, err = settingsruntime.Lookup(cfg)
	require.Error(t, err)
	owner, err := llmruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, other, owner)
	_, err = trafficruntime.Lookup(cfg)
	require.NoError(t, err)
	s.shutdownForTest()
	_, err = trafficruntime.Lookup(cfg)
	require.Error(t, err)
	_, err = interceptruntime.Get(cfg)
	require.Error(t, err)
	_, err = llmruntime.NewReviewClient(cfg)
	require.Error(t, err)
}

func TestBindingSharesStartupState(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}})
	cfg := s.bindForTest(t)
	proxy, err := trafficruntime.Lookup(cfg)
	require.NoError(t, err)
	settings, err := settingsruntime.Lookup(cfg)
	require.NoError(t, err)
	models, err := llmruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, settings, proxy.Settings)
	require.Same(t, settings, models.Proxy.Settings)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, registry, models.Tasks)
	require.NotSame(t, taskruntime.Get(), s.registry)
}
