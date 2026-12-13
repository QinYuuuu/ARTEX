package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	taskhandler "github.com/Autumn-27/artex/api/handler/tasks"
	"github.com/Autumn-27/artex/common/dto"
	statuscomponent "github.com/Autumn-27/artex/component/status"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTasksRuntimeLifecycleAndSnapshots(t *testing.T) {
	s := &Server{m: &Manager{life: &Lifetime{}, taskRuntime: registryForTest(map[string]*Task{"7": {ID: "7", Status: "done", SourceTaskIDs: []int64{1}, LLMProfileIDs: []int64{2}}}, "7")}, ctx: t.Context(), engine: NewEngine(nil)}
	cfg, err := s.bindRuntime()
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
}

func TestActiveQueuedTaskUsesSharedRuntime(t *testing.T) {
	s := &Server{
		m: &Manager{life: &Lifetime{}, taskRuntime: registryForTest(map[string]*Task{
			"7": {ID: "7", Status: "done"},
			"8": {ID: "8", Queued: true},
		}, "7"),
		},
		ctx: t.Context(), engine: NewEngine(nil),
	}
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	h, err := taskhandler.New(cfg)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/api/active", strings.NewReader(`{"id":"8"}`))
	w := httptest.NewRecorder()
	h.SetActive(w, r)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.JSONEq(t, `{"active":"8"}`, w.Body.String())
	active := s.m.ResolveTask("active")
	require.NotNil(t, active)
	require.Equal(t, "8", active.ID)
	require.True(t, active.lifecycleSnapshot().Queued)
	require.False(t, s.engine.Started("8"))
	_, err = taskhandler.New(cfg)
	require.NoError(t, err)
	require.Equal(t, "8", s.m.ResolveTask("active").ID, "constructing another handler must preserve selection")
}

func TestReportTaskResolutionUsesSharedSelection(t *testing.T) {
	pg := &db.DB{}
	registry := registryForTest(map[string]*Task{
		"7": {ID: "7", Description: "first", Goal: "first goal", Store: pg.Exploration(70)},
		"8": {ID: "8", Description: "second", Goal: "second goal", Store: pg.Exploration(80)},
	}, "7")
	m := &Manager{life: &Lifetime{}, taskRuntime: registry}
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
	m := &Manager{life: &Lifetime{}, taskRuntime: registryForTest(map[string]*Task{"7": task}, "")}
	s := &Server{m: m, ctx: t.Context(), engine: NewEngine(m)}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	cfg, err := s.bindRuntime()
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
	cfg, err := s.bindRuntime()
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

func TestTaskGoalListIsScopedToRequestedTask(t *testing.T) {
	m, err := newTestManager(t, t.TempDir(), "")
	require.NoError(t, err)
	first, err := m.CreateTaskWithOptions("first", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	second, err := m.CreateTaskWithOptions("second", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	require.Equal(t, second.ID, m.ResolveTask("active").ID)
	_, err = first.Store.AddGoal(map[string]any{"text": "first goal"}, "human")
	require.NoError(t, err)

	s := &Server{m: m, engine: NewEngine(m), ctx: t.Context()}
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	handler, err := taskhandler.New(cfg)
	require.NoError(t, err)
	list := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/tasks/"+id+"/goals", nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		handler.ListGoals(rec, req)
		return rec
	}
	rec := list(first.ID)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"text":"first goal"`)
	rec = list(second.ID)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"goals":[]}`, rec.Body.String())
	rec = list("active")
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.JSONEq(t, `{"error":"task not found"}`, rec.Body.String())
}

func TestTaskGoalDeleteNotifiesOnlyOwningTask(t *testing.T) {
	m, err := newTestManager(t, t.TempDir(), "")
	require.NoError(t, err)
	owner, err := m.CreateTaskWithOptions("first", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	other, err := m.CreateTaskWithOptions("second", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	gid, err := owner.Store.AddGoal(map[string]any{"text": " first goal "}, "human")
	require.NoError(t, err)
	s := &Server{m: m, engine: NewEngine(m), ctx: t.Context()}
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	handler, err := taskhandler.New(cfg)
	require.NoError(t, err)
	remove := func(id, goal string, status int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodDelete, "/api/tasks/"+id+"/goals/"+goal, nil)
		req.SetPathValue("id", id)
		req.SetPathValue("gid", goal)
		rec := httptest.NewRecorder()
		handler.DeleteGoal(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		require.Zero(t, s.engine.inflightCount(id))
		if status == http.StatusOK {
			require.JSONEq(t, `{"ok":true}`, rec.Body.String())
		}
	}

	goal := strconv.FormatInt(gid, 10)
	remove(other.ID, goal, http.StatusNotFound)
	require.Empty(t, other.drainTriggers())
	require.True(t, s.engine.BeginDelete(owner.ID))
	remove(owner.ID, "bad", http.StatusConflict)
	s.engine.AbortDelete(owner.ID, true)
	remove(owner.ID, "bad", http.StatusBadRequest)
	require.Empty(t, owner.drainTriggers())

	remove(owner.ID, goal, http.StatusOK)
	node, err := owner.Store.GetNode(gid)
	require.NoError(t, err)
	require.Nil(t, node)
	events := owner.drainTriggers()
	require.Len(t, events, 1)
	require.Equal(t, "goal_deleted", events[0].Kind)
	require.Equal(t, "first goal", events[0].Detail)
	require.Empty(t, other.drainTriggers())
	require.False(t, s.engine.Started(owner.ID))
	remove(owner.ID, goal, http.StatusNotFound)
	require.Empty(t, owner.drainTriggers())
}

func TestTaskGoalEditResumesOnlyOwningTask(t *testing.T) {
	m, err := newTestManager(t, t.TempDir(), "")
	require.NoError(t, err)
	require.NoError(t, setAdmissionConcurrency(m, true, 1))
	owner, err := m.CreateTaskWithOptions("first", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	other, err := m.CreateTaskWithOptions("second", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	gid, err := owner.Store.AddGoal(map[string]any{"text": "before"}, "human")
	require.NoError(t, err)
	require.NoError(t, m.SetTaskStatus(owner.ID, "done"))
	s := newAdmissionTestServer(m, func(*Task) bool { return false })
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	handler, err := taskhandler.New(cfg)
	require.NoError(t, err)
	edit := func(id string, status int) *httptest.ResponseRecorder {
		t.Helper()
		goal := strconv.FormatInt(gid, 10)
		req := httptest.NewRequest(http.MethodPatch, "/api/tasks/"+id+"/goals/"+goal,
			strings.NewReader(`{"text":" after ","vulnclass":" authz "}`))
		req.SetPathValue("id", id)
		req.SetPathValue("gid", goal)
		rec := httptest.NewRecorder()
		handler.EditGoal(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		require.Zero(t, s.engine.inflightCount(id))
		return rec
	}
	edit(other.ID, http.StatusNotFound)
	require.Empty(t, other.drainTriggers())
	require.Equal(t, "done", owner.lifecycleSnapshot().Status)
	require.Empty(t, owner.drainTriggers())

	rec := edit(owner.ID, http.StatusOK)
	var got dto.Goal
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, strconv.FormatInt(gid, 10), got.ID)
	require.Equal(t, "after", got.Text)
	require.Equal(t, "authz", got.VulnClass)
	require.Equal(t, "human", got.Origin)
	events := owner.drainTriggers()
	require.Len(t, events, 1)
	require.Equal(t, "goal_edited", events[0].Kind)
	require.Equal(t, "before", events[0].OldGoal)
	require.Equal(t, "after", events[0].NewGoal)
	state := owner.lifecycleSnapshot()
	require.Equal(t, "running", state.Status)
	require.True(t, state.Queued)
	require.Equal(t, "resume", state.QueueMode)
	require.False(t, other.lifecycleSnapshot().Queued)
}

func TestTaskGoalAdditionLinksAndResumesOnlyOwningTask(t *testing.T) {
	m, err := newTestManager(t, t.TempDir(), "")
	require.NoError(t, err)
	require.NoError(t, setAdmissionConcurrency(m, true, 1))
	owner, err := m.CreateTaskWithOptions("first", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	other, err := m.CreateTaskWithOptions("second", "", db.TaskCreateOptions{})
	require.NoError(t, err)
	require.Equal(t, other.ID, m.ResolveTask("active").ID)
	require.NoError(t, m.SetTaskStatus(owner.ID, "done"))
	s := newAdmissionTestServer(m, func(*Task) bool { return false })
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	handler, err := taskhandler.New(cfg)
	require.NoError(t, err)
	add := func(body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+owner.ID+"/goals", strings.NewReader(body))
		req.SetPathValue("id", owner.ID)
		rec := httptest.NewRecorder()
		handler.AddGoal(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		require.Zero(t, s.engine.inflightCount(owner.ID))
		return rec
	}
	require.True(t, s.engine.BeginDelete(owner.ID))
	add("{", http.StatusConflict)
	s.engine.AbortDelete(owner.ID, false)
	add("{", http.StatusBadRequest)
	require.Empty(t, owner.drainTriggers())
	require.Equal(t, "done", owner.lifecycleSnapshot().Status)

	rec := add(`{"text":" new goal ","vulnclass":" authz "}`, http.StatusOK)
	var got dto.Goal
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "new goal", got.Text)
	require.Equal(t, "authz", got.VulnClass)
	require.Equal(t, "human", got.Origin)
	require.Equal(t, "open", got.State)
	gid, err := strconv.ParseInt(got.ID, 10, 64)
	require.NoError(t, err)
	origin, err := owner.Store.OriginFactID()
	require.NoError(t, err)
	require.Positive(t, origin)
	edges, err := owner.Store.Edges(10)
	require.NoError(t, err)
	require.Contains(t, edges, db.Edge{From: origin, Rel: db.RelSpawns, To: gid})
	events := owner.drainTriggers()
	require.Len(t, events, 1)
	require.Equal(t, "goal", events[0].Kind)
	require.Equal(t, []string{"new goal"}, events[0].Goals)
	state := owner.lifecycleSnapshot()
	require.Equal(t, "running", state.Status)
	require.True(t, state.Queued)
	require.Equal(t, "resume", state.QueueMode)
	require.Empty(t, other.drainTriggers())
	require.False(t, other.lifecycleSnapshot().Queued)
}
