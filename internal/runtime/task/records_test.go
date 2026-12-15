package task

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestRecordOwnsRuntimeState(t *testing.T) {
	at := time.Unix(1_700_000_000, 123_456_789)
	category, profile, active := int64(7), int64(8), int64(9)
	row := &db.Task{
		ID: 1, ExplorationID: 2, Name: "task", Description: "description", Goal: "goal",
		ParentRef: "parent", TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: true,
		CreatedAt: at, PinnedAt: &at, CategoryID: &category, CategoryName: "category",
		Status: "running", Paused: true, Queued: true, QueuedAt: &at, QueueMode: "resume",
		CompletedAt: &at, FirstRunAt: &at, DeadlineAt: &at,
		SourceTaskIDs: []int64{3}, CompanyIDs: []int64{4},
		LLMProfileID: &profile, ActiveLLMProfileID: &active, LLMProfileIDs: []int64{8, 9},
		LLMChainRevision: 10, LLMFailoverState: "ready", LLMFailoverReason: "reason",
	}
	task := handleFromRecord(row, "", nil)
	info := task.Info()
	require.Equal(t, dto.TaskInfo{
		ID: "1", ExplorationID: 2, Description: "description", Goal: "goal", CreatedAt: at.Unix(),
		ParentRef: "parent", TimeoutSeconds: 300, PlanHeartbeatSeconds: 600, CoverageEnabled: true,
	}, info)
	state, model := task.SnapshotLifecycle(), task.TaskLLMState()
	require.Equal(t, "task", state.Name)
	require.Equal(t, "running", state.Status)
	require.True(t, state.Paused)
	require.True(t, state.Queued)
	require.Equal(t, "resume", state.QueueMode)
	require.Equal(t, "category", state.CategoryName)
	require.Equal(t, at.UnixNano(), state.QueuedAt)
	for _, value := range []int64{task.Info().CreatedAt, state.PinnedAt, state.CompletedAt, state.FirstRunAt, state.DeadlineAt} {
		require.Equal(t, at.Unix(), value)
	}
	require.EqualValues(t, 7, *state.CategoryID)
	require.Equal(t, []int64{3}, state.SourceTaskIDs)
	require.Equal(t, []int64{4}, state.CompanyIDs)
	require.Equal(t, LLMState{
		ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{8, 9},
		ChainRevision: 10, FailoverState: "ready", FailoverReason: "reason",
	}, model)
	// Mutating the persistence record must not change the live owner.
	row.Description, row.Goal, row.TimeoutSeconds = "edited", "edited", 1
	require.Equal(t, info, task.Info())
	category, profile, active = 99, 99, 99
	row.SourceTaskIDs[0], row.CompanyIDs[0], row.LLMProfileIDs[0] = 99, 99, 99
	require.Equal(t, state, task.SnapshotLifecycle())
	require.Equal(t, model, task.TaskLLMState())
}

func TestTaskRestoreKeepsExistingHandlesAndSelection(t *testing.T) {
	first := NewHandle(dto.TaskInfo{ID: "1"}, LifecycleSnapshot{Name: "live"}, LLMState{}, nil)
	first.NotifyGoal([]string{"pending goal"})
	wakeups := first.Wakeups()
	registry := &taskRegistry{}
	registry.Write(func(w Writer) { w.Put(first); w.SetActive("1") })
	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ListTasks().Return([]*db.Task{
		{ID: 1, Name: "stale persisted value"},
		{ID: 2, Name: "newer", CreatedAt: time.Unix(100, 0)},
	}, nil).Twice()
	loaded := registry.LoadExisting(store, nil)
	require.Len(t, loaded, 1)
	require.Equal(t, "2", loaded[0].TaskID())
	require.Same(t, first, registry.Resolve("active"))
	require.Equal(t, "live", registry.Resolve("1").SnapshotLifecycle().Name)
	require.Empty(t, registry.LoadExisting(store, nil))
	require.Same(t, loaded[0], registry.Resolve("2"))
	require.Equal(t, wakeups, first.Wakeups())
	require.Len(t, wakeups, 1)
	require.Equal(t, []dto.TaskTriggerEvent{{Kind: "goal", Goals: []string{"pending goal"}}}, first.DrainTriggers())
}

func TestTaskInsertPreservesParentWithoutChangingStoredRow(t *testing.T) {
	row := &db.Task{ID: 7, ExplorationID: 70}
	registry := &taskRegistry{execution: &execution{}}
	child, err := registry.CommitCreation("3", false, func() (*db.Task, error) { return row, nil })
	require.NoError(t, err)
	require.Equal(t, "3", child.Info().ParentRef)
	require.Empty(t, row.ParentRef)
}

func TestTaskRestoreIsolatesExecution(t *testing.T) {
	row := &db.Task{ID: 7, ExplorationID: 70, Status: "running", Paused: true}
	old := handleFromRecord(row, "", nil)
	old.NotifyHint([]string{"old hint"})
	old.Hooks().PreToolUse(t.Context(), "Read", nil)
	registry := &taskRegistry{}
	registry.Write(func(w Writer) { w.Put(old); w.SetActive("7") })
	registry.Forget("7", 7)

	store := mockdb.NewMockTaskStore(t)
	store.EXPECT().ListTasks().Return([]*db.Task{row}, nil).Once()
	loaded := registry.LoadExisting(store, nil)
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
	registry := &taskRegistry{}
	store := mockdb.NewMockTaskStore(t)
	rows := []*db.Task{{ID: 1, CreatedAt: time.Unix(100, 0)}, {ID: 2, CreatedAt: time.Unix(200, 0)}}
	store.EXPECT().ListTasks().Return(rows, errors.New("read failed")).Once()
	require.Empty(t, registry.LoadExisting(store, nil))
	require.Empty(t, registry.Ordered())
	require.Empty(t, registry.ActiveID())

	store.EXPECT().ListTasks().Return(rows, nil).Once()
	require.Len(t, registry.LoadExisting(store, nil), 2)
	require.Equal(t, "2", registry.ActiveID())
}
