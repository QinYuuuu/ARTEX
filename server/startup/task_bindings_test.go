package startup

import (
	"strconv"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func (s *Setup) createTaskForTest(t *testing.T, registry taskruntime.Registry, row db.Task) {
	t.Helper()
	store := s.taskStore.(*mockdb.MockTaskStore)
	store.EXPECT().CreateTaskWithOptions(row.Description, row.Goal, db.TaskCreateOptions{}).Return(&row, nil).Once()
	_, err := registry.CommitCreation(dto.TaskCreation{Description: row.Description, Goal: row.Goal})
	require.NoError(t, err)
	require.True(t, registry.Exists(strconv.FormatInt(row.ID, 10)))
}

func TestAssembliesShareRegistryWithoutResettingSelection(t *testing.T) {
	a := testAssembly(&Setup{life: &Resources{}})
	registry, err := taskruntime.Lookup(a.bindForTest(t))
	require.NoError(t, err)
	a.createTaskForTest(t, registry, db.Task{ID: 1})
	a.createTaskForTest(t, registry, db.Task{ID: 2, SourceTaskIDs: []int64{1}})
	require.True(t, a.registry.SelectActive("1"))
	b := testAssembly(&Setup{life: &Resources{}, registry: a.registry})
	other, err := taskruntime.Lookup(b.bindForTest(t))
	require.NoError(t, err)
	view, ok := other.ResolveTask("1")
	require.True(t, ok)
	require.False(t, view.State().Started, "binding must not start existing tasks")
	require.Equal(t, "1", b.registry.ActiveID())
	require.True(t, b.registry.SelectActive("2"))
	require.Equal(t, "2", a.registry.ActiveID())
	require.False(t, a.registry.SelectActive("unknown"))
	require.False(t, a.registry.SelectActive(""))
	require.Equal(t, "2", b.registry.ActiveID())
	a.registry.Forget("1", 1)
	remaining := b.registry.List()
	require.Len(t, remaining, 1)
	require.Equal(t, "2", remaining[0].Info.ID)
	require.Empty(t, b.registry.TaskSources("2"))
	a.shutdownForTest()
	require.Equal(t, "2", b.registry.ActiveID(), "a borrower must not reset shared task state on close")
	b.registry.Forget("2", 2)
	require.Empty(t, a.registry.ActiveID())
	require.NotNil(t, a.registry.List(), "empty task lists remain an empty slice")
}

func TestTaskArchiveRuntimeLifecycle(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	registry, signal, err := taskruntime.LookupArchives(cfg)
	require.NoError(t, err)
	s.createTaskForTest(t, registry, db.Task{ID: 1})
	s.createTaskForTest(t, registry, db.Task{ID: 2, SourceTaskIDs: []int64{1}})
	require.Empty(t, signal.Wake(), "binding the runtime must not wake or start archive jobs")
	bound, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, registry, bound)
	require.Equal(t, s.registry.Get("2").Info, registry.Get("2").Info)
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
	s.createTaskForTest(t, runtime, db.Task{ID: 7, CategoryID: &id, CategoryName: "before", Status: "done"})
	require.NoError(t, runtime.CommitCategoryChange(id, func() (*dto.TaskCategory, error) { return &dto.TaskCategory{ID: id, Name: "after"}, nil }))
	require.Equal(t, "after", runtime.Get("7").Lifecycle.CategoryName)
	view, ok := runtime.ResolveTask("7")
	require.True(t, ok)
	require.False(t, view.State().Started)
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestExplorationRuntimeLifecycleAndActiveTask(t *testing.T) {
	s := testAssembly(&Setup{life: &Resources{}})
	cfg := s.bindForTest(t)
	exploration, err := explorationruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.agents, exploration.Chat)
	require.Same(t, s.models, s.agents.Runtime)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	s.createTaskForTest(t, registry, db.Task{ID: 1, ExplorationID: 10, Description: "first", SourceTaskIDs: []int64{3}})
	s.createTaskForTest(t, registry, db.Task{ID: 2, ExplorationID: 20})
	require.True(t, registry.SelectActive("1"))
	require.Equal(t, s.registry.Get("1").Info, registry.Get("1").Info)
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
	s.createTaskForTest(t, registry, db.Task{ID: 7, Status: "done", SourceTaskIDs: []int64{1},
		LLMProfileIDs: []int64{2},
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
	view, ok := registry.ResolveTask("7")
	require.True(t, ok)
	require.False(t, view.State().Started, "publishing a task must not start work")
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
}
