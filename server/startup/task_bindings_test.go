package startup

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	chatruntime "github.com/Autumn-27/artex/internal/runtime/chat"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func createTaskForTest(t *testing.T, registry taskruntime.Registry, initial dto.TaskInitialState) taskruntime.Handle {
	t.Helper()
	_, err := registry.CommitCreation(false, func() (dto.TaskInitialState, error) { return initial, nil })
	require.NoError(t, err)
	task, ok := registry.LookupExact(initial.Info.ID)
	require.True(t, ok)
	return task
}

func TestAssembliesShareRegistryWithoutResettingSelection(t *testing.T) {
	a := testAssembly(&Setup{life: &Resources{}})
	registry, err := taskruntime.Lookup(a.bindForTest(t))
	require.NoError(t, err)
	first := createTaskForTest(t, registry, dto.TaskInitialState{Info: dto.TaskInfo{ID: "1"}})
	second := createTaskForTest(t, registry, dto.TaskInitialState{
		Info: dto.TaskInfo{ID: "2"}, Lifecycle: dto.TaskLifecycle{SourceTaskIDs: []int64{1}},
	})
	require.True(t, a.registry.SelectActive("1"))
	b := testAssembly(&Setup{life: &Resources{}, registry: a.registry})
	b.bindForTest(t)
	require.False(t, b.scheduler.Engine().Started("1"), "binding must not start existing tasks")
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
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	registry, signal, err := taskruntime.LookupArchives(cfg)
	require.NoError(t, err)
	createTaskForTest(t, registry, dto.TaskInitialState{Info: dto.TaskInfo{ID: "1"}})
	createTaskForTest(t, registry, dto.TaskInitialState{
		Info: dto.TaskInfo{ID: "2"}, Lifecycle: dto.TaskLifecycle{SourceTaskIDs: []int64{1}},
	})
	require.Empty(t, signal.Wake(), "binding the runtime must not wake or start archive jobs")
	bound, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, registry, bound)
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
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	runtime, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	task := createTaskForTest(t, runtime, dto.TaskInitialState{
		Info: dto.TaskInfo{ID: "7"}, Lifecycle: dto.TaskLifecycle{CategoryID: &id, CategoryName: "before", Status: "done"},
	})
	require.NoError(t, runtime.CommitCategoryChange(id, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: id, Name: "after"}, nil }))
	require.Equal(t, "after", task.SnapshotLifecycle().CategoryName)
	require.False(t, s.scheduler.Engine().Started("7"))
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestExplorationRuntimeLifecycleAndActiveTask(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	exploration, err := explorationruntime.Lookup(cfg)
	require.NoError(t, err)
	chat, err := chatruntime.LookupExecution(cfg)
	require.NoError(t, err)
	agents := chat.(llmruntime.TaskChatExecution).Models
	require.Same(t, &agents.Execution, exploration.Chat)
	require.Same(t, s.models, agents.Runtime)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	createTaskForTest(t, registry, dto.TaskInitialState{
		Info: dto.TaskInfo{ID: "1", ExplorationID: 10, Description: "first"}, Lifecycle: dto.TaskLifecycle{SourceTaskIDs: []int64{3}},
	})
	createTaskForTest(t, registry, dto.TaskInitialState{Info: dto.TaskInfo{ID: "2", ExplorationID: 20}})
	require.True(t, registry.SelectActive("1"))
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
	require.False(t, registry.IsDeleting("2"))
	s.scheduler.BeginDelete("2")
	require.True(t, registry.IsDeleting("2"))
	require.NotEmpty(t, s.life.bindings)
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = explorationruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestTasksRuntimeLifecycleAndSnapshots(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	registry, scheduler, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	createTaskForTest(t, registry, dto.TaskInitialState{
		Info: dto.TaskInfo{ID: "7"}, Lifecycle: dto.TaskLifecycle{Status: "done", SourceTaskIDs: []int64{1}},
		LLM: dto.TaskLLMState{ProfileIDs: []int64{2}},
	})
	shared, sameScheduler, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, registry, shared)
	require.Same(t, s.scheduler, scheduler)
	require.Same(t, scheduler, sameScheduler)
	require.Equal(t, "7", s.registry.ActiveID())
	require.Len(t, registry.List(), 1)
	snapshot := registry.Get("7")
	require.Equal(t, "done", snapshot.Status)
	snapshot.Lifecycle.SourceTaskIDs[0] = 99
	snapshot.LLM.ProfileIDs[0] = 99
	require.Equal(t, []int64{1}, registry.Get("7").Lifecycle.SourceTaskIDs)
	require.Equal(t, []int64{2}, registry.Get("7").LLM.ProfileIDs)
	require.Nil(t, registry.Get("007"))
	require.Zero(t, registry.LastActivity("7"))
	require.False(t, s.scheduler.Engine().Started("7"), "publishing a task must not start work")
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
}
