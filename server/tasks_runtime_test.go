package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	taskhandler "github.com/Autumn-27/artex/api/handler/tasks"
	"github.com/Autumn-27/artex/common/dto"
	statuscomponent "github.com/Autumn-27/artex/component/status"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTasksRuntimeLifecycleAndSnapshots(t *testing.T) {
	s := &Server{m: &Manager{taskRuntime: registryForTest(map[string]*Task{"7": {ID: "7", Status: "done", SourceTaskIDs: []int64{1}, LLMProfileIDs: []int64{2}}}, "7")}, ctx: t.Context(), engine: NewEngine(nil)}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := taskhandler.New(cfg)
		require.NoError(t, err)
	}
	registry, runtime, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	shared, again, err := taskruntime.LookupExecution(cfg)
	require.NoError(t, err)
	require.Same(t, runtime, again)
	require.Same(t, registry, shared)
	require.Equal(t, "7", s.m.taskRegistry().ActiveID())
	require.Len(t, runtime.List(), 1)
	snapshot := runtime.Get("7")
	require.Equal(t, "done", snapshot.Status)
	snapshot.SourceTaskIDs[0] = "99"
	snapshot.LLMProfileIDs[0] = 99
	require.Equal(t, []string{"1"}, runtime.Get("7").SourceTaskIDs)
	require.Equal(t, []int64{2}, runtime.Get("7").LLMProfileIDs)
	require.Nil(t, runtime.Get("007"))
	require.Zero(t, runtime.LastActivity("7"))
	require.False(t, s.engine.Started("7"), "constructing handlers must not start work")
	require.NoError(t, s.m.Close())
	_, err = taskruntime.LookupQueries(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, _, err = taskruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestActiveQueuedTaskUsesSharedRuntime(t *testing.T) {
	s := &Server{
		m: &Manager{taskRuntime: registryForTest(map[string]*Task{
			"7": {ID: "7", Status: "done"},
			"8": {ID: "8", Queued: true},
		}, "7"),
		},
		ctx: t.Context(), engine: NewEngine(nil),
	}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	h, err := taskhandler.New(cfg)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/api/active", strings.NewReader(`{"id":"8"}`))
	w := httptest.NewRecorder()
	h.SetActive(w, r)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.JSONEq(t, `{"active":"8"}`, w.Body.String())
	require.Equal(t, "8", s.m.ActiveTask().ID)
	require.True(t, s.m.ActiveTask().lifecycleSnapshot().Queued)
	require.False(t, s.engine.Started("8"))
	_, err = taskhandler.New(cfg)
	require.NoError(t, err)
	require.Equal(t, "8", s.m.ActiveTask().ID, "constructing another handler must preserve selection")
}

func TestReportTaskResolutionUsesSharedSelection(t *testing.T) {
	pg := &db.DB{}
	registry := registryForTest(map[string]*Task{
		"7": {ID: "7", Description: "first", Goal: "first goal", Store: pg.Exploration(70)},
		"8": {ID: "8", Description: "second", Goal: "second goal", Store: pg.Exploration(80)},
	}, "7")
	m := &Manager{taskRuntime: registry}
	for _, id := range []string{"7", "8"} {
		require.True(t, registry.SelectActive(id))
		source, ok := registry.ReportSource("")
		require.True(t, ok)
		task := m.ResolveTask("active")
		require.Equal(t, id, task.ID)
		require.Equal(t, dto.TaskReportSource{Description: task.Description, Goal: task.Goal, ExplorationID: task.Store.ID()}, source)
	}
}

func TestTaskMetadataUpdatesOnlyDisplayFields(t *testing.T) {
	task := &Task{ID: "7", Name: "before", Status: "done", CategoryName: "category", notify: make(chan struct{}, 1)}
	task.SetMetadata(dto.TaskMetadata{Name: "after", PinnedAt: 100})
	state := task.lifecycleSnapshot()
	require.Equal(t, "after", state.Name)
	require.EqualValues(t, 100, state.PinnedAt)
	require.Equal(t, "done", state.Status)
	require.Equal(t, "category", state.CategoryName)
	snapshot := task.TaskSnapshot(state.Status)
	require.True(t, snapshot.Pinned)
	require.Equal(t, time.Unix(100, 0).Format(time.RFC3339), snapshot.PinnedAt)
	task.SetMetadata(dto.TaskMetadata{Name: "after"})
	snapshot = task.TaskSnapshot(state.Status)
	require.False(t, snapshot.Pinned)
	require.Empty(t, snapshot.PinnedAt)
	require.Empty(t, task.notify)
}

func TestTaskConstraintsShareOperationBarrier(t *testing.T) {
	task := &Task{ID: "7", ExpID: 70}
	m := &Manager{taskRuntime: registryForTest(map[string]*Task{"7": task}, "")}
	s := &Server{m: m, ctx: t.Context(), engine: NewEngine(m)}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	tasks, err := taskcomponent.New(cfg)
	require.NoError(t, err)
	expID, ok := m.taskRegistry().ExplorationID("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)

	release, err := tasks.PrepareConstraint(t.Context(), "7", "add")
	require.NoError(t, err)
	require.EqualValues(t, 1, s.engine.inflightCount("7"))
	require.True(t, s.engine.BeginDelete("7"))
	defer s.engine.AbortDelete("7", false)
	_, err = tasks.PrepareConstraint(t.Context(), "7", "edit")
	require.EqualError(t, err, "任务正在删除,无法修改约束")
	release()
	require.Zero(t, s.engine.inflightCount("7"))
	require.False(t, s.engine.Started("7"))
}

func TestTaskQueriesSharePublishedMetadataAndEngine(t *testing.T) {
	m, err := newTestManager(t, t.TempDir(), "")
	require.NoError(t, err)
	first, err := m.CreateTaskWithOptions("first", "goal", db.TaskCreateOptions{})
	require.NoError(t, err)
	second, err := m.CreateTaskWithOptions("second", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	s := &Server{m: m, engine: NewEngine(m), ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	tasks, err := taskcomponent.New(cfg)
	require.NoError(t, err)
	stats, err := statuscomponent.New(cfg, "dev")
	require.NoError(t, err)

	name, pinned := "updated", true
	updated, err := tasks.UpdateMetadata(t.Context(), first.ID, dto.TaskMetadataPatch{Name: &name, Pinned: &pinned})
	require.NoError(t, err)
	require.True(t, updated.Pinned)
	require.Equal(t, name, updated.Name)
	s.engine.touch(first.ID)
	list, err := tasks.List(t.Context())
	require.NoError(t, err)
	require.Equal(t, second.ID, list.Active)
	require.Len(t, list.Tasks, 2)
	require.Equal(t, first.ID, list.Tasks[0].ID)
	require.Equal(t, m.List()[0].ID, list.Tasks[0].ID)
	require.Equal(t, updated.PinnedAt, list.Tasks[0].PinnedAt)
	require.Equal(t, s.engine.LastActivity(first.ID), list.Tasks[0].LastActivity)
	require.Positive(t, list.Tasks[0].LastActivity)
	detail, err := tasks.Get(t.Context(), first.ID)
	require.NoError(t, err)
	require.Equal(t, updated, detail)
	require.Zero(t, detail.LastActivity, "heartbeat belongs to the list and statistics only")
	for id, want := range map[string]*Task{"active": second, first.ID: first} {
		result, err := stats.Stats(t.Context(), id)
		require.NoError(t, err)
		require.NotNil(t, result.ActiveTask)
		require.Equal(t, want.ID, result.ActiveTask.ID)
		require.Equal(t, want.Description, result.ActiveTask.Description)
		require.Equal(t, s.engine.LastActivity(want.ID), result.ActiveTask.LastActivity)
		require.False(t, s.engine.Started(want.ID))
	}
}
