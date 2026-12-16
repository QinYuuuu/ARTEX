package llm

import (
	"sync"
	"sync/atomic"
	"testing"

	mockassembly "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/agent/assembly"
	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	"github.com/stretchr/testify/require"
)

func TestChatUnavailableReasonUsesProfileStore(t *testing.T) {
	profiles := mockdb.NewMockLLMStore(t)
	e := Execution{Runtime: &Runtime{profiles: profiles}}
	profiles.EXPECT().ListProfiles().Return(nil, nil).Once()
	require.Contains(t, e.ChatUnavailableReason(), "尚未配置 LLM")

	profiles.EXPECT().ListProfiles().Return([]*db.LLMProfile{{ID: 1}}, nil).Once()
	profiles.EXPECT().ActiveProfile().Return(nil, nil).Once()
	require.Contains(t, e.ChatUnavailableReason(), "没有已激活的 LLM 配置")
}

type agentEnv struct {
	options *mockcomponent.MockAgentOptions
	roles   []string
	onBuild func()
	tasks   *mockruntime.MockModelTasks
	engine  *mockruntime.MockEngine
}

type agentProfiles struct {
	healthStore
	db.LLMStore
	profiles map[int64]*db.LLMProfile
	pool     bool
}

func (s *agentProfiles) ActiveProfile() (*db.LLMProfile, error)       { return s.profiles[1], nil }
func (s *agentProfiles) ProfileByID(id int64) (*db.LLMProfile, error) { return s.profiles[id], nil }
func (s *agentProfiles) LLMRetryPolicy() db.LLMRetryPolicy            { return db.LLMRetryPolicy{} }
func (s *agentProfiles) GetBool(key string, fallback bool) bool {
	if key == "llm_pool_enabled" {
		return s.pool
	}
	return fallback
}
func (s *agentProfiles) PoolProfiles() ([]*db.LLMProfile, error) {
	return []*db.LLMProfile{s.profiles[1], s.profiles[2]}, nil
}

type agentBindings struct{ db.AgentStore }

func (agentBindings) GetAgentByKey(key string) (*db.Agent, error) {
	switch key {
	case "bound":
		return &db.Agent{LLMProfileID: new(int64(2))}, nil
	case "missing":
		return &db.Agent{LLMProfileID: new(int64(3))}, nil
	}
	return nil, nil
}

func agentFixture(t *testing.T) (TaskExecution, *agentEnv, *agentProfiles) {
	t.Helper()
	store := &agentProfiles{profiles: map[int64]*db.LLMProfile{
		1: {ID: 1, Name: "active", Model: "first", Format: "openai", APIKey: "key", IsDefault: true},
		2: {ID: 2, Name: "other", Model: "second", Format: "openai", APIKey: "key"},
	}}
	r := &Runtime{}
	r.initialize(nil, store, store, store)
	t.Cleanup(r.Close)
	r.agents = agentBindings{}
	env := &agentEnv{
		options: mockcomponent.NewMockAgentOptions(t),
		tasks:   mockruntime.NewMockModelTasks(t),
		engine:  mockruntime.NewMockEngine(t),
	}
	env.options.EXPECT().CurrentWebSearch().Run(func() {
		if env.onBuild != nil {
			env.onBuild()
		}
	}).Return(dto.WebSearchOptions{}).Maybe()
	for _, key := range []string{"worker", "planner", "mainagent"} {
		env.options.EXPECT().RoleOptions(key).Run(func(role string) {
			env.roles = append(env.roles, role)
		}).Return(dto.AgentRunOptions{MaxTurns: 4, RunSeconds: 23}).Maybe()
	}
	settings := mockruntime.NewMockSettingsState(t)
	settings.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{}).Maybe()
	execution := Execution{Runtime: r, Dir: t.TempDir(), Proxy: trafficruntime.AgentProxy{Settings: settings}, Options: env.options, Tasks: env.tasks}
	return TaskExecution{Execution: execution, Engine: env.engine}, env, store
}

func TestActivePublicationAndProfileInvalidation(t *testing.T) {
	e, env, store := agentFixture(t)
	store.pool = true
	pin := int64(1)
	require.False(t, e.Ready())
	require.False(t, e.ChatReady())
	first := e.ResolveChat("", &pin)
	require.NotNil(t, first)
	require.Nil(t, e.ResolveChat("", nil))
	bound := e.ResolveChat("bound", &pin)
	require.NotNil(t, bound)
	require.NotSame(t, first, bound)
	require.Same(t, bound, e.ResolveChat("", new(int64(2))))
	require.Nil(t, e.ResolveChat("missing", &pin))

	env.tasks.EXPECT().NotifyActive().Once()
	e.ReapplyActive()
	require.True(t, e.Ready())
	require.True(t, e.ChatReady())
	cfg, name, on := e.Current()
	require.True(t, on)
	require.Equal(t, "active", name)
	require.Equal(t, "first", cfg.Model)
	prov, _, _ := e.ProviderForProfile(pin)
	direct, dc, ok := e.DirectProvider()
	require.True(t, ok)
	require.Same(t, prov, direct)
	require.Equal(t, cfg, dc)
	global, gc, ok := e.GlobalProvider()
	require.True(t, ok)
	require.NotSame(t, direct, global)
	require.Equal(t, cfg, gc)
	fallback := e.ResolveChat("", nil)
	require.Same(t, fallback, e.ResolveChat("missing", &pin))
	env.tasks.AssertNumberOfCalls(t, "NotifyActive", 1)

	bundle := e.AgentsForTask("1")
	bad := cfg
	bad.Proxy = "://invalid"
	require.Error(t, e.Apply(bad, "bad"))
	require.Same(t, bundle, e.AgentsForTask("1"))
	require.Same(t, fallback, e.ResolveChat("", nil))
	require.Equal(t, "active", e.snapshot().name)
	env.tasks.AssertNumberOfCalls(t, "NotifyActive", 1)

	e.InvalidateProfiles()
	require.NotSame(t, bundle, e.AgentsForTask("1"))
	require.NotSame(t, first, e.ResolveChat("", &pin))
	require.NotSame(t, bound, e.ResolveChat("bound", nil))
	next, _, _ := e.ProviderForProfile(pin)
	require.NotSame(t, prov, next)
	require.Same(t, fallback, e.ResolveChat("", nil), "fallback stays live until successful reload")
	env.tasks.EXPECT().NotifyActive().Once()
	require.NoError(t, e.Rebuild())
	require.NotSame(t, fallback, e.ResolveChat("", nil))
	env.tasks.AssertNumberOfCalls(t, "NotifyActive", 2)
}

func TestChatBuildCannotRepopulateInvalidatedEntry(t *testing.T) {
	e, env, store := agentFixture(t)
	started, resume := make(chan struct{}), make(chan struct{})
	var builds atomic.Int32
	env.onBuild = func() {
		if builds.Add(1) == 1 {
			close(started)
			<-resume
		}
	}
	done := make(chan *agent.ChatAgent, 1)
	go func() { done <- e.ResolveChat("bound", nil) }()
	<-started
	store.profiles[2].Model = "replacement"
	e.InvalidateProfiles()
	winner := e.ResolveChat("bound", nil)
	close(resume)
	require.NotNil(t, winner)
	require.Same(t, winner, <-done)
	require.Same(t, winner, e.ResolveChat("bound", nil))
	_, cfg, _ := e.ProviderForProfile(2)
	require.Equal(t, "replacement", cfg.Model)
	require.EqualValues(t, 2, builds.Load())
}

func TestConcurrentAgentLookupAndTaskEviction(t *testing.T) {
	e, env, _ := agentFixture(t)
	var wg sync.WaitGroup
	var chats [24]*agent.ChatAgent
	var tasks [24]*TaskAgents
	for i := range chats {
		wg.Go(func() {
			chats[i] = e.ResolveChat("bound", nil)
			tasks[i] = e.AgentsForTask("one")
		})
	}
	wg.Wait()
	require.NotNil(t, chats[0])
	require.Equal(t, []string{"worker", "planner", "mainagent"}, env.roles)
	require.NotNil(t, tasks[0].Planner)
	require.NotNil(t, tasks[0].Worker)
	require.NotNil(t, tasks[0].Main)
	goals := tasks[0].Goals.GoalProvider.(*taskRouter)
	require.Equal(t, "goals", goals.agentKey)
	require.Equal(t, "one", goals.taskID)
	require.Same(t, e.Runtime, goals.models)
	for i := range chats {
		require.Same(t, chats[0], chats[i])
		require.Same(t, tasks[0], tasks[i])
	}
	second := e.AgentsForTask("two")
	e.EvictTask("one")
	require.NotSame(t, tasks[0], e.AgentsForTask("one"))
	require.Same(t, second, e.AgentsForTask("two"))
	e.RefreshAgents()
	require.NotSame(t, second, e.AgentsForTask("two"))
	require.Same(t, chats[0], e.ResolveChat("bound", nil))
	env.tasks.AssertNotCalled(t, "NotifyActive")
}

func TestTaskAvailabilityHonorsBindingAndExhaustion(t *testing.T) {
	e, env, _ := agentFixture(t)
	state := taskruntime.LLMState{}
	require.False(t, e.TaskAvailable(state, "worker"))
	require.True(t, e.TaskAvailable(state, "bound"))
	state.ProfileIDs = []int64{1}
	state.ActiveID = &state.ProfileIDs[0]
	require.True(t, e.TaskAvailable(state, "worker", "bound"))
	env.tasks.EXPECT().NotifyActive().Once()
	e.ReapplyActive()
	require.True(t, e.TaskAvailable(taskruntime.LLMState{}, "worker"))
	require.False(t, e.TaskAvailable(state))
	state.ActiveID = nil
	require.False(t, e.TaskAvailable(state, "worker", "bound"))
	require.True(t, e.TaskAvailable(state, "bound"))
}

func TestIncompleteExecutionDoesNotPublishOwner(t *testing.T) {
	e, _, _ := agentFixture(t)
	cfg := &config.Config{RuntimeID: t.Name()}
	noOptions, noTasks, noSettings := e.Execution, e.Execution, e.Execution
	noOptions.Options = nil
	noTasks.Tasks = nil
	noSettings.Proxy.Settings = nil
	for _, incomplete := range []Execution{noOptions, noTasks, noSettings} {
		_, err := BindExecution(cfg, incomplete)
		require.ErrorContains(t, err, "environment")
		_, err = Lookup(cfg)
		require.ErrorContains(t, err, "not initialized")
	}
}

func TestExecutionBindingSharesOwnerAndReleasesAccess(t *testing.T) {
	e, env, _ := agentFixture(t)
	e.Assembler = mockassembly.NewMockToolAssembler(t)
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := BindExecution(cfg, e.Execution)
	require.NoError(t, err)
	t.Cleanup(release)
	first, err := LookupExecution(cfg)
	require.NoError(t, err)
	env.tasks.EXPECT().NotifyActive().Once()
	first.ReapplyActive()
	second, err := LookupExecution(cfg)
	require.NoError(t, err)
	r, err := Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, r, first)
	require.Same(t, first, second)
	bound := first.(*binding)
	require.Same(t, e.Runtime, bound.Runtime)
	require.Same(t, e.Assembler, bound.Assembler)
	require.Same(t, bound.ResolveChat("bound", nil), e.ResolveChat("bound", nil))
	release()
	_, err = LookupExecution(cfg)
	require.Error(t, err)
	require.True(t, r.Ready())
	other := &Runtime{}
	other.initialize(nil, nil, nil, nil)
	t.Cleanup(other.Close)
	releaseOther, err := Bind(cfg, other)
	require.NoError(t, err)
	t.Cleanup(releaseOther)
	_, err = LookupExecution(cfg)
	require.ErrorContains(t, err, "environment")
	require.False(t, other.Ready())
	e.AgentsForTask("one")
	e.Runtime.Close()
	require.False(t, r.Ready())
	require.False(t, r.ChatReady())
	require.Empty(t, e.Runtime.tasks)
	require.Empty(t, e.Runtime.provByProfile)
}

func TestResolveTaskAgentsTracksBindingAndExhaustion(t *testing.T) {
	var execution TaskExecution
	resolve := execution.ResolveTaskAgents
	state := taskruntime.LLMState{ProfileIDs: []int64{1}, ActiveID: new(int64(1))}
	task := taskruntime.NewHandle(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{}, state, nil)
	p, w := resolve(task)
	require.Nil(t, p)
	require.Nil(t, w)

	bound, env, _ := agentFixture(t)
	execution = bound
	require.False(t, execution.Ready())
	p, w = resolve(task)
	require.NotNil(t, p)
	require.NotNil(t, w)

	env.tasks.EXPECT().NotifyActive().Once()
	execution.ReapplyActive()
	require.True(t, execution.Ready())
	state.ActiveID = nil
	state.ChainRevision++
	task.SetTaskLLMState(state)
	p, w = resolve(task)
	require.Nil(t, p)
	require.Nil(t, w)
}

func TestRestoreOnStartupProviderPrecedence(t *testing.T) {
	t.Setenv("ARTEX_LLM_PROVIDER", "openai")
	t.Setenv("OPENAI_API_KEY", "env-key")
	t.Setenv("ARTEX_LLM_MODEL", "from-env")
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("ARTEX_LLM_PROXY", "")
	t.Run("saved profile", func(t *testing.T) {
		e, env, _ := agentFixture(t)
		env.tasks.EXPECT().NotifyActive().Once()
		e.RestoreOnStartup()
		cfg, name, ready := e.Current()
		require.True(t, ready)
		require.Equal(t, "active", name)
		require.Equal(t, "first", cfg.Model)
	})
	t.Run("environment fallback", func(t *testing.T) {
		e, env, store := agentFixture(t)
		delete(store.profiles, 1)
		env.tasks.EXPECT().NotifyActive().Once()
		e.RestoreOnStartup()
		cfg, name, ready := e.Current()
		require.True(t, ready)
		require.Empty(t, name)
		require.Equal(t, "from-env", cfg.Model)
	})
	t.Run("invalid saved provider stays idle", func(t *testing.T) {
		e, _, store := agentFixture(t)
		store.profiles[1].Proxy = "://invalid"
		e.RestoreOnStartup()
		require.False(t, e.Ready())
	})
}
