package startup

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	triggerruntime "github.com/Autumn-27/artex/internal/runtime/trigger"
	"github.com/stretchr/testify/require"
)

func (s *Setup) bindForTest(t *testing.T) *config.Config {
	t.Helper()
	require.NoError(t, s.initRuntimeResources(&config.Config{DataDir: t.TempDir()}))
	t.Cleanup(s.shutdownForTest)
	b := &runtimeBindings{ctx: t.Context()}
	require.NoError(t, b.bind(s))
	s.agents = b.agents
	return s.runtimeConfig
}

func TestConcurrentRuntimeBindingHasOneOwner(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}})
	t.Cleanup(s.shutdownForTest)
	require.NoError(t, s.initRuntimeResources(&config.Config{DataDir: t.TempDir()}))
	b := &runtimeBindings{ctx: t.Context()}
	type result struct {
		registry taskruntime.Registry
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

func TestBindingFailureUnwindsOnlyItsOwnRegistrations(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}})
	t.Cleanup(s.shutdownForTest)
	require.NoError(t, s.initRuntimeResources(&config.Config{DataDir: t.TempDir()}))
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
	require.Nil(t, b.agents)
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
	other.SetRecordingEnabled(true)
	require.True(t, owner.RecordingEnabled())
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
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	proxy, err := trafficruntime.Lookup(cfg)
	require.NoError(t, err)
	settings, err := settingsruntime.Lookup(cfg)
	require.NoError(t, err)
	models, err := llmruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, settings, proxy.Settings)
	require.Same(t, settings, s.agents.Proxy.Settings)
	borrowed, err := llmruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, models, borrowed)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	task := createTaskForTest(t, registry, dto.TaskInitialState{Info: dto.TaskInfo{ID: "7"}})
	require.Empty(t, task.Wakeups())
	s.agents.OnApplied()
	require.Len(t, task.Wakeups(), 1)
	require.NotSame(t, taskruntime.Get(), s.registry)
}

func TestModelRuntimeBindingLifecycle(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	models, err := llmruntime.Lookup(cfg)
	require.NoError(t, err)
	models.SetRecordingEnabled(true)
	require.True(t, s.models.RecordingEnabled())
	require.Nil(t, db.GetDB(), "runtime binding must not initialize the database")
	s.shutdownForTest()
	_, err = llmruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTriggerRuntimeBindingLifecycle(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	queue, err := triggerruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NotNil(t, queue)
	require.Nil(t, db.GetDB())
	s.shutdownForTest()
	_, err = triggerruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestChatRuntimeBindingLifecycle(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)

	state, err := chatruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NoError(t, state.WithLock(func(turns *chatruntime.Locked) error {
		turns.Start("7", nil)
		return nil
	}))
	again, err := chatruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, state, again)
	require.True(t, state.Busy("7"))
	execution, err := chatruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.IsType(t, chatruntime.TaskChatExecution{}, execution)
	chat := execution.(chatruntime.TaskChatExecution)
	require.Equal(t, s.dir, chat.Dir)
	require.Same(t, s.scheduler, chat.Scheduler)
	require.NotNil(t, chat.Events)
	require.Nil(t, db.GetDB())
	require.NotEmpty(t, s.life.bindings)
	s.shutdownForTest()
	_, err = chatruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chatruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
