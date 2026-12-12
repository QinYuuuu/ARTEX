package task

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type queueHandle struct {
	fixtureHandle
	queued func() bool
}

func (h queueHandle) IsQueued() bool { return h.queued() }

func TestActiveSelectionAndQueueLookup(t *testing.T) {
	var registry Registry
	require.Empty(t, registry.ActiveID())
	registry.Write(func(tasks Writer) {
		tasks.Put(queueHandle{fixtureHandle: "7", queued: func() bool {
			require.True(t, registry.mu.TryLock(), "queue lookup must release the registry lock before reading the handle")
			registry.mu.Unlock()
			return true
		}})
	})
	require.True(t, registry.SelectActive("7"))
	for _, id := range []string{"", "007", " 7 ", "missing"} {
		require.False(t, registry.SelectActive(id))
		require.Equal(t, "7", registry.ActiveID())
	}
	queued, exists := registry.TaskQueued("7")
	require.True(t, exists)
	require.True(t, queued)

	registry.Write(func(tasks Writer) { tasks.Delete("7") })
	require.Empty(t, registry.ActiveID(), "a missing handle must not be reported as active")
	queued, exists = registry.TaskQueued("7")
	require.False(t, exists)
	require.False(t, queued)
}

type explorationHandle struct {
	fixtureHandle
	snapshot func() dto.ExplorationTask
}

func (h explorationHandle) ExplorationSnapshot() dto.ExplorationTask { return h.snapshot() }

func TestResolveExplorationTaskKeepsSelectedHandle(t *testing.T) {
	var registry Registry
	first := dto.ExplorationTask{ID: "7", ExplorationID: 17, Description: "first", SourceTaskIDs: []int64{3}}
	registry.Write(func(tasks Writer) {
		tasks.Put(explorationHandle{fixtureHandle: "7", snapshot: func() dto.ExplorationTask {
			require.True(t, registry.mu.TryLock(), "snapshot must run outside the registry lock")
			registry.mu.Unlock()
			require.True(t, registry.SelectActive("8"))
			return first
		}})
		tasks.Put(fixtureHandle("8"))
		tasks.SetActive("7")
	})

	task, ok := registry.ResolveExplorationTask("active")
	require.True(t, ok)
	require.Equal(t, first, task)
	task, ok = registry.ResolveExplorationTask("")
	require.True(t, ok)
	require.Equal(t, "8", task.ID)
	for _, id := range []string{"007", " 7 ", "missing", "ACTIVE"} {
		task, ok = registry.ResolveExplorationTask(id)
		require.False(t, ok)
		require.Zero(t, task)
	}
	registry.Write(func(tasks Writer) { tasks.SetActive("") })
	for _, id := range []string{"", "active"} {
		_, ok = registry.ResolveExplorationTask(id)
		require.False(t, ok)
	}
	task, ok = registry.ResolveExplorationTask("7")
	require.True(t, ok)
	require.Equal(t, first, task)
}
