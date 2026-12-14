package server

import (
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskRegistryWorkContextAndNotify(t *testing.T) {
	task := &Task{TaskInfo: dto.TaskInfo{ID: "7", ExplorationID: 70, CoverageEnabled: true}}
	registry := registryForTest(map[string]*Task{"7": task}, "7")
	work, ok := registry.WorkContext("7")
	require.True(t, ok)
	require.Equal(t, dto.TaskWorkContext{ID: 7, ExplorationID: 70, CoverageEnabled: true}, work)
	registry.Notify("7")
	registry.Notify("7")
	require.Len(t, task.state.Wakeups(), 1, "pending wakeups are coalesced")
}

func TestServersShareRegistryWithoutResettingSelection(t *testing.T) {
	first := &Task{TaskInfo: dto.TaskInfo{ID: "1"}}
	second := taskWithLifecycleForTest(&Task{TaskInfo: dto.TaskInfo{ID: "2"}}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{1}})
	registry := registryForTest(map[string]*Task{"1": first, "2": second}, "1")
	a := testServer(&Runtime{life: &Lifetime{}, registry: registry})
	b := testServer(&Runtime{life: &Lifetime{}, registry: registry})
	require.Same(t, first, b.taskRegistry().Resolve("active"))
	require.True(t, b.taskRegistry().SelectActive("2"))
	require.Same(t, second, a.taskRegistry().Resolve("active"))
	require.False(t, a.taskRegistry().SelectActive("unknown"))
	require.False(t, a.taskRegistry().SelectActive(""))
	require.Same(t, second, b.taskRegistry().Resolve("active"))
	a.taskRegistry().Forget("1", 1)
	require.Equal(t, []*Task{second}, taskHandles(b.taskRegistry().Ordered()))
	require.Empty(t, second.state.SnapshotLifecycle().SourceTaskIDs)
	a.shutdownForTest()
	require.Same(t, second, b.taskRegistry().Resolve("active"), "a borrower must not reset shared task state on close")
	b.taskRegistry().Forget("2", 2)
	require.Nil(t, a.taskRegistry().Resolve("active"))
	require.NotNil(t, taskHandles(a.taskRegistry().Ordered()), "empty task lists remain an empty slice")
}

func TestTaskRestoreKeepsExistingHandlesAndSelection(t *testing.T) {
	first := taskWithLifecycleForTest(&Task{TaskInfo: dto.TaskInfo{ID: "1"}}, taskruntime.LifecycleSnapshot{Name: "live"})
	first.NotifyGoal([]string{"pending goal"})
	wakeups := first.state.Wakeups()
	registry := registryForTest(map[string]*Task{"1": first}, "1")
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ListTasks().Return([]*db.Task{
		{ID: 1, Name: "stale persisted value"},
		{ID: 2, Name: "newer", CreatedAt: time.Unix(100, 0)},
	}, nil).Twice()
	storage := taskStorage{tasks: store, pg: &db.DB{}}
	loaded := storage.loadExisting(registry)
	require.Len(t, loaded, 1)
	require.Equal(t, "2", loaded[0].ID)
	require.Same(t, first, registry.Resolve("active"))
	require.Equal(t, "live", taskHandle(registry.Resolve("1")).state.SnapshotLifecycle().Name)
	require.Empty(t, storage.loadExisting(registry))
	require.Same(t, loaded[0], registry.Resolve("2"))
	require.Equal(t, wakeups, first.state.Wakeups())
	require.Len(t, wakeups, 1)
	require.Equal(t, []dto.TaskTriggerEvent{{Kind: "goal", Goals: []string{"pending goal"}}}, first.state.DrainTriggers())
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
