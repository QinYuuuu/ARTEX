package server

import (
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestTaskRegistryWorkContextAndNotify(t *testing.T) {
	task := &Task{ID: "7", ExpID: 70, CoverageEnabled: true, notify: make(chan struct{}, 1)}
	registry := registryForTest(map[string]*Task{"7": task}, "7")
	work, ok := registry.WorkContext("7")
	require.True(t, ok)
	require.Equal(t, dto.TaskWorkContext{ID: 7, ExplorationID: 70, CoverageEnabled: true}, work)
	registry.Notify("7")
	registry.Notify("7")
	require.Len(t, task.notify, 1, "pending wakeups are coalesced")
}

func TestManagersShareRegistryWithoutResettingSelection(t *testing.T) {
	first := &Task{ID: "1"}
	second := &Task{ID: "2", SourceTaskIDs: []int64{1}}
	registry := registryForTest(map[string]*Task{"1": first, "2": second}, "1")
	a, b := &Manager{life: &Lifetime{}, taskRuntime: registry}, &Manager{life: &Lifetime{}, taskRuntime: registry}
	require.Same(t, first, b.ResolveTask("active"))
	require.True(t, b.taskRegistry().SelectActive("2"))
	require.Same(t, second, a.ResolveTask("active"))
	require.False(t, a.taskRegistry().SelectActive("unknown"))
	require.False(t, a.taskRegistry().SelectActive(""))
	require.Same(t, second, b.ResolveTask("active"))
	a.taskRegistry().Forget("1", 1)
	require.Equal(t, []*Task{second}, b.List())
	require.Empty(t, second.lifecycleSnapshot().SourceTaskIDs)
	require.NoError(t, a.Close())
	require.Same(t, second, b.ResolveTask("active"), "a borrower must not reset shared task state on close")
	b.taskRegistry().Forget("2", 2)
	require.Nil(t, a.ResolveTask("active"))
	require.NotNil(t, a.List(), "empty task lists remain an empty slice")
}

func TestTaskRestoreKeepsExistingHandlesAndSelection(t *testing.T) {
	first := &Task{ID: "1", Name: "live"}
	registry := registryForTest(map[string]*Task{"1": first}, "1")
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ListTasks().Return([]*db.Task{
		{ID: 1, Name: "stale persisted value"},
		{ID: 2, Name: "newer", CreatedAt: time.Unix(100, 0)},
	}, nil).Twice()
	m := &Manager{life: &Lifetime{}, taskRuntime: registry, taskStore: store, pg: &db.DB{}}
	loaded := m.LoadExisting()
	require.Len(t, loaded, 1)
	require.Equal(t, "2", loaded[0].ID)
	require.Same(t, first, m.ResolveTask("active"))
	require.Equal(t, "live", m.ResolveTask("1").lifecycleSnapshot().Name)
	require.Empty(t, m.LoadExisting())
	require.Same(t, loaded[0], m.ResolveTask("2"))
}
