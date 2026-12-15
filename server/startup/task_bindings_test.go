package startup

import (
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func registryForTest(active string, tasks ...taskruntime.Handle) taskruntime.Registry {
	registry := taskruntime.NewRegistry()
	registry.Write(func(entries taskruntime.Writer) {
		for _, task := range tasks {
			entries.Put(task)
		}
		entries.SetActive(active)
	})
	return registry
}

func newTestHandle(info dto.TaskInfo) taskruntime.Handle {
	return taskWithLifecycleForTest(info, taskruntime.LifecycleSnapshot{})
}

func taskWithLifecycleForTest(info dto.TaskInfo, state taskruntime.LifecycleSnapshot) taskruntime.Handle {
	return taskruntime.NewHandle(info, state, taskruntime.LLMState{}, nil)
}

// Use a private registry, model runtime and mocked settings without publishing bindings.
func testTaskAssembly(t *testing.T, rt *Setup) *Setup {
	t.Helper()
	if rt.life == nil {
		rt.life = &Resources{}
	}
	s := testAssembly(rt)
	settings := mockcomponent.NewMockSettings(t)
	settings.EXPECT().Workers().Return(1).Maybe()
	s.initTaskExecution(t.Context(), settings, nil, &llmruntime.TaskExecution{})
	return s
}

func TestAssembliesShareRegistryWithoutResettingSelection(t *testing.T) {
	first := newTestHandle(dto.TaskInfo{ID: "1"})
	second := taskWithLifecycleForTest(dto.TaskInfo{ID: "2"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}})
	registry := registryForTest("1", first, second)
	a := testAssembly(&Setup{life: &Resources{}, registry: registry})
	b := testAssembly(&Setup{life: &Resources{}, registry: registry})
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

func TestTaskArchiveRuntimeLifecycle(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}, registry: registryForTest("2",
		newTestHandle(dto.TaskInfo{ID: "1"}),
		taskWithLifecycleForTest(dto.TaskInfo{ID: "2"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}}),
	)})
	cfg := s.bindForTest(t)
	_, signal, err := taskruntime.LookupArchives(cfg)
	require.NoError(t, err)
	require.Empty(t, signal.Wake(), "binding the runtime must not wake or start archive jobs")
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.registry.Resolve("2"), registry.Resolve("2"))
	sources := registry.TaskSources("2")
	require.Equal(t, []int64{1}, sources)
	sources[0] = 99
	require.Equal(t, []int64{1}, registry.TaskSources("2"))
	s.registry.Forget("1", 1)
	require.Empty(t, registry.TaskSources("2"))

	_, _, err = taskruntime.LookupArchiveWorker(cfg)
	require.NoError(t, err)
	s.shutdownForTest()
	_, _, err = taskruntime.LookupArchiveWorker(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupArchives(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTaskCategoryRuntimeLifecycle(t *testing.T) {
	id := int64(3)
	task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{CategoryID: &id, CategoryName: "before", Status: "done"})
	s := testAssembly(&Setup{life: &Resources{}, registry: registryForTest("", task)})
	cfg := s.bindForTest(t)
	runtime, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.NoError(t, runtime.CommitCategoryChange(id, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: id, Name: "after"}, nil }))
	require.Equal(t, "after", task.SnapshotLifecycle().CategoryName)
	require.False(t, s.scheduler.Runs.Started("7"))
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestExplorationRuntimeLifecycleAndActiveTask(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}, registry: registryForTest("1",
		taskWithLifecycleForTest(dto.TaskInfo{ID: "1", ExplorationID: 10, Description: "first"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{3}}),
		newTestHandle(dto.TaskInfo{ID: "2", ExplorationID: 20}),
	)})
	cfg := s.bindForTest(t)
	exploration, err := explorationruntime.Lookup(cfg)
	require.NoError(t, err)
	chat, err := chatruntime.LookupExecution(cfg)
	require.NoError(t, err)
	agents := chat.(llmruntime.TaskChatExecution).Models
	require.Same(t, &agents.Execution, exploration.Chat)
	require.Same(t, s.models, agents.Runtime)
	queries, err := taskruntime.LookupQueries(cfg)
	require.NoError(t, err)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.registry.Resolve("1"), registry.Resolve("1"))
	task, ok := registry.ResolveExplorationTask("active")
	require.True(t, ok)
	require.Equal(t, dto.ExplorationTask{ID: "1", ExplorationID: 10, Description: "first", SourceTaskIDs: []int64{3}}, task)
	task.SourceTaskIDs[0] = 99
	require.Equal(t, []int64{3}, registry.TaskSources("1"))
	require.True(t, s.registry.SelectActive("2"))
	task, ok = registry.ResolveExplorationTask("")
	require.True(t, ok)
	require.Equal(t, "2", task.ID)
	require.EqualValues(t, 20, task.ExplorationID)
	require.False(t, queries.IsDeleting("2"))
	s.scheduler.Runs.BeginDelete("2")
	require.True(t, queries.IsDeleting("2"))
	require.NotEmpty(t, s.life.bindings)
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = explorationruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTasksRuntimeLifecycleAndSnapshots(t *testing.T) {
	task := taskWithLifecycleForTest(dto.TaskInfo{ID: "7"}, taskruntime.LifecycleSnapshot{Status: "done", SourceTaskIDs: []int64{1}})
	task.SetTaskLLMState(taskruntime.LLMState{ProfileIDs: []int64{2}})
	s := testAssembly(&Setup{life: &Resources{}, registry: registryForTest("7", task)})
	cfg := s.bindForTest(t)
	registry, runtime, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	shared, again, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, runtime, again)
	require.Same(t, registry, shared)
	require.Equal(t, "7", s.registry.ActiveID())
	require.Len(t, runtime.List(), 1)
	snapshot := runtime.Get("7")
	require.Equal(t, "done", snapshot.Status)
	snapshot.Lifecycle.SourceTaskIDs[0] = 99
	snapshot.LLM.ProfileIDs[0] = 99
	require.Equal(t, []int64{1}, runtime.Get("7").Lifecycle.SourceTaskIDs)
	require.Equal(t, []int64{2}, runtime.Get("7").LLM.ProfileIDs)
	require.Nil(t, runtime.Get("007"))
	require.Zero(t, runtime.LastActivity("7"))
	require.False(t, s.scheduler.Runs.Started("7"), "binding the runtime must not start work")
	s.shutdownForTest()
	_, err = taskruntime.LookupQueries(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
}
