package task

import (
	"sync"
	"sync/atomic"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/require"
)

type testProvider struct {
	prov llm.Provider
	cfg  dto.ModelConfig
}

type testModels struct {
	revision atomic.Uint64
	profiles map[int64]testProvider
	global   testProvider
}

func (m *testModels) AgentRevision() uint64          { return m.revision.Load() }
func (m *testModels) Ready() bool                    { return m.global.prov != nil }
func (m *testModels) ProfileAvailable(id int64) bool { return m.profiles[id].prov != nil }
func (m *testModels) AgentBindingProvider(role string) (llm.Provider, dto.ModelConfig, bool) {
	if role == "bound" {
		return m.ProviderForProfile(2)
	}
	return nil, dto.ModelConfig{}, false
}
func (m *testModels) ProviderForProfile(id int64) (llm.Provider, dto.ModelConfig, bool) {
	entry := m.profiles[id]
	return entry.prov, entry.cfg, entry.prov != nil
}
func (m *testModels) GlobalProvider() (llm.Provider, dto.ModelConfig, bool) {
	return m.global.prov, m.global.cfg, m.Ready()
}
func (m *testModels) LoadProfileConfig(id int64) (dto.ModelConfig, bool) {
	return m.profiles[id].cfg, m.ProfileAvailable(id)
}

func agentFixture(t *testing.T) (*agentCache, *testModels, *mockcomponent.MockAgentOptions) {
	t.Helper()
	models := &testModels{profiles: map[int64]testProvider{
		1: {prov: &scriptedLLMProvider{}},
		2: {prov: &scriptedLLMProvider{}},
	}}
	options := mockcomponent.NewMockAgentOptions(t)
	e := testEngine()
	e.agents = &agentCache{
		dir: t.TempDir(), options: options, proxy: testProxy{}, control: e.control,
		models: models, resources: e.resources, store: mockdb.NewMockTaskStore(t),
	}
	return e.agents, models, options
}

func TestConcurrentAgentLookupAndTaskEviction(t *testing.T) {
	cache, models, options := agentFixture(t)
	for _, role := range []string{"worker", "planner", "mainagent"} {
		options.EXPECT().RoleOptions(role).Return(dto.AgentRunOptions{}).Times(4)
	}
	var wg sync.WaitGroup
	var tasks [24]*taskAgents
	for i := range tasks {
		wg.Go(func() { tasks[i] = cache.forTask("one") })
	}
	wg.Wait()
	require.NotNil(t, tasks[0].Planner)
	require.NotNil(t, tasks[0].Worker)
	require.NotNil(t, tasks[0].Main)
	goals := tasks[0].Goals.GoalProvider.(*taskRouter)
	require.Equal(t, "goals", goals.agentKey)
	require.Equal(t, "one", goals.taskID)
	require.Same(t, models, goals.models)
	for _, bundle := range tasks {
		require.Same(t, tasks[0], bundle)
	}
	second := cache.forTask("two")
	cache.evict("one")
	require.NotSame(t, tasks[0], cache.forTask("one"))
	require.Same(t, second, cache.forTask("two"))
	models.revision.Add(1)
	require.NotSame(t, second, cache.forTask("two"))
}

func TestAgentBuildRetriesIfModelChangedDuringConstruction(t *testing.T) {
	cache, models, options := agentFixture(t)
	options.EXPECT().RoleOptions("worker").Run(func(string) { models.revision.Add(1) }).Return(dto.AgentRunOptions{}).Once()
	options.EXPECT().RoleOptions("worker").Return(dto.AgentRunOptions{}).Once()
	for _, key := range []string{"planner", "mainagent"} {
		options.EXPECT().RoleOptions(key).Return(dto.AgentRunOptions{}).Twice()
	}
	bundle := cache.forTask("one")
	require.Same(t, bundle, cache.forTask("one"))
	require.Equal(t, models.AgentRevision(), cache.revision)
}

func TestTaskAvailabilityHonorsBindingAndExhaustion(t *testing.T) {
	cache, models, options := agentFixture(t)
	state := LLMState{}
	require.False(t, cache.modelsAvailable(state, "worker"))
	require.True(t, cache.modelsAvailable(state, "bound"))
	state.ProfileIDs = []int64{1}
	state.ActiveID = &state.ProfileIDs[0]
	require.True(t, cache.modelsAvailable(state, "worker", "bound"))
	task := taskstate.NewHandle(dto.TaskInfo{ID: "7"}, LifecycleSnapshot{}, state, nil)
	for _, key := range []string{"worker", "planner", "mainagent"} {
		options.EXPECT().RoleOptions(key).Return(dto.AgentRunOptions{}).Once()
	}
	cache.store.(*mockdb.MockTaskStore).EXPECT().TaskLLMProfiles(int64(7)).Return([]db.TaskLLMProfile{{ProfileID: 1}}, nil).Times(3)
	p, w := cache.resolve(task)
	require.NotNil(t, p)
	require.NotNil(t, w)
	require.Same(t, cache.forTask("7").Main, cache.mainAgent(task))
	models.global = models.profiles[1]
	require.True(t, cache.modelsAvailable(LLMState{}, "worker"))
	require.False(t, cache.modelsAvailable(state))
	state.ActiveID = nil
	state.ChainRevision++
	task.SetTaskLLMState(state)
	require.False(t, cache.modelsAvailable(state, "worker", "bound"))
	require.True(t, cache.modelsAvailable(state, "bound"))
	p, w = cache.resolve(task)
	require.Nil(t, p)
	require.Nil(t, w)
	require.Nil(t, cache.mainAgent(task))
}
