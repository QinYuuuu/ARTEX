package task

import (
	"errors"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestTaskRestoreKeepsExistingHandlesAndSelection(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	registry := &taskRegistry{execution: &execution{Recovery: recovery}}
	first := NewHandle(dto.TaskInfo{ID: "1"}, LifecycleSnapshot{Name: "live"}, LLMState{}, nil)
	first.NotifyGoal([]string{"pending goal"})
	wakeups := first.Wakeups()
	registry.write(func(w registryWriter) { w.Put(first); w.SetActive("1") })
	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "1"}, Lifecycle: dto.TaskLifecycle{Name: "stale persisted value"}},
		{Info: dto.TaskInfo{ID: "2", CreatedAt: 100}, Lifecycle: dto.TaskLifecycle{Name: "newer"}},
	}, nil).Twice()
	loaded := registry.loadExisting()
	require.Len(t, loaded, 1)
	require.Equal(t, "2", loaded[0].TaskID())
	require.Same(t, first, registry.Resolve("active"))
	require.Equal(t, "live", registry.Resolve("1").SnapshotLifecycle().Name)
	require.Empty(t, registry.loadExisting())
	require.Same(t, loaded[0], registry.Resolve("2"))
	require.Equal(t, wakeups, first.Wakeups())
	require.Len(t, wakeups, 1)
	require.Equal(t, []dto.TaskTriggerEvent{{Kind: "goal", Goals: []string{"pending goal"}}}, first.DrainTriggers())
}

func TestTaskRestoreIsolatesExecution(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	registry := &taskRegistry{execution: &execution{Recovery: recovery}}
	initial := dto.TaskInitialState{Info: dto.TaskInfo{ID: "7", ExplorationID: 70}, Lifecycle: dto.TaskLifecycle{Status: "running", Paused: true}}
	old := registry.newHandle(initial)
	old.NotifyHint([]string{"old hint"})
	old.Hooks().PreToolUse(t.Context(), "Read", nil)
	registry.write(func(w registryWriter) { w.Put(old); w.SetActive("7") })
	registry.Forget("7", 7)

	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{initial}, nil).Once()
	loaded := registry.loadExisting()
	require.Len(t, loaded, 1)
	current := loaded[0]
	require.Same(t, current, registry.Resolve("active"))
	require.Equal(t, old.Info(), current.Info())
	require.NotSame(t, old, current)
	require.Empty(t, current.Wakeups())
	require.Empty(t, current.DrainTriggers())
	audit, ok := registry.AuditSnapshot("7")
	require.True(t, ok)
	require.Equal(t, dto.TaskAudit{Entries: []dto.TaskAuditEntry{}, Attributions: map[string]int{}}, audit)
	current.Hooks().PreToolUse(t.Context(), "Write", nil)
	audit, ok = registry.AuditSnapshot("7")
	require.True(t, ok)
	require.Len(t, audit.Entries, 1)
	require.Equal(t, "Write", audit.Entries[0].Tool)
	audit.Entries[0].Tool = "changed"
	audit.Attributions["changed"] = 1
	again, ok := current.AuditSnapshot()
	require.True(t, ok)
	require.Equal(t, "Write", again.Entries[0].Tool)
	require.Empty(t, again.Attributions)
	oldAudit, ok := old.AuditSnapshot()
	require.True(t, ok)
	require.Len(t, oldAudit.Entries, 1)
	require.Equal(t, "Read", oldAudit.Entries[0].Tool)
}

func TestLoadExistingPublishesOnlyAfterSuccessfulRead(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	registry := &taskRegistry{execution: &execution{Recovery: recovery}}
	rows := []dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "1", CreatedAt: 100}},
		{Info: dto.TaskInfo{ID: "2", CreatedAt: 200}},
	}
	recovery.EXPECT().ListTasks().Return(rows, errors.New("read failed")).Once()
	require.Empty(t, registry.loadExisting())
	require.Empty(t, registry.Ordered())
	require.Empty(t, registry.ActiveID())

	recovery.EXPECT().ListTasks().Run(func() {
		require.True(t, registry.state().mu.TryLock(), "task reads must run outside the membership lock")
		registry.state().mu.Unlock()
	}).Return(rows, nil).Once()
	require.Len(t, registry.loadExisting(), 2)
	require.Equal(t, "2", registry.ActiveID())
}
