package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	taskhandler "github.com/Autumn-27/artex/api/handler/tasks"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func TestTasksRuntimeLifecycleAndSnapshots(t *testing.T) {
	s := &Server{m: &Manager{active: "7", tasks: map[string]*Task{"7": {ID: "7", Status: "done", SourceTaskIDs: []int64{1}, LLMProfileIDs: []int64{2}}}}, ctx: t.Context(), engine: NewEngine(nil)}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := taskhandler.New(cfg)
		require.NoError(t, err)
	}
	runtime, err := legacy.Get(cfg)
	require.NoError(t, err)
	require.Equal(t, "7", runtime.ActiveID())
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
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestActiveQueuedTaskUsesSharedRuntime(t *testing.T) {
	s := &Server{
		m: &Manager{active: "7", tasks: map[string]*Task{
			"7": {ID: "7", Status: "done"},
			"8": {ID: "8", Queued: true},
		}},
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
	s := &Server{m: &Manager{active: "7", tasks: map[string]*Task{
		"7": {ID: "7", Description: "first", Goal: "first goal", Store: pg.Exploration(70)},
		"8": {ID: "8", Description: "second", Goal: "second goal", Store: pg.Exploration(80)},
	}}}
	runtime := s.tasksRuntime()
	for _, id := range []string{"", "active", "7"} {
		source, ok := runtime.ResolveReportTask(id)
		require.True(t, ok)
		require.Equal(t, dto.TaskReportSource{Description: "first", Goal: "first goal", ExplorationID: 70}, source)
	}
	first, ok := runtime.ResolveReportTask("active")
	require.True(t, ok)
	require.True(t, runtime.SetActive("8"))
	second, ok := runtime.ResolveReportTask("")
	require.True(t, ok)
	require.Equal(t, "second", second.Description)
	require.EqualValues(t, 80, second.ExplorationID)
	require.Equal(t, "first", first.Description, "a report keeps the task selected when it began")
	for _, id := range []string{"missing", " 7 ", "007"} {
		_, ok := runtime.ResolveReportTask(id)
		require.False(t, ok)
	}
	s.m.active = ""
	_, ok = runtime.ResolveReportTask("active")
	require.False(t, ok)
	_, ok = runtime.ResolveReportTask("7")
	require.True(t, ok, "explicit task selection does not require an active task")
}

func TestTasksMetadataCommitBeforePublication(t *testing.T) {
	for _, failure := range []error{nil, errors.New("write failed")} {
		store := mockdb.NewMockTaskStore(t)
		task := &Task{ID: "7", Name: "before", Status: "done"}
		m := &Manager{taskStore: store, tasks: map[string]*Task{"7": task}}
		s := &Server{m: m}
		name, pinned := "after", true
		now := time.Unix(100, 0)
		store.EXPECT().UpdateTask(int64(7), db.TaskPatch{Name: &name, Pinned: &pinned}).Run(func(int64, db.TaskPatch) {
			require.Equal(t, "before", task.lifecycleSnapshot().Name)
			require.Zero(t, task.lifecycleSnapshot().PinnedAt)
			if m.taskStateMu.TryLock() {
				m.taskStateMu.Unlock()
				t.Fatal("metadata lock must cover persistence and publication")
			}
		}).Return(&db.Task{Name: name, PinnedAt: &now}, failure).Once()
		out, err := s.tasksRuntime().UpdateMetadata("7", dto.TaskMetadataPatch{Name: &name, Pinned: &pinned})
		if failure != nil {
			require.ErrorIs(t, err, failure)
			require.Nil(t, out)
			require.Equal(t, "before", task.lifecycleSnapshot().Name)
			require.Zero(t, task.lifecycleSnapshot().PinnedAt)
		} else {
			require.NoError(t, err)
			require.Equal(t, name, out.Name)
			require.True(t, out.Pinned)
			require.EqualValues(t, 100, task.lifecycleSnapshot().PinnedAt)
		}
		require.Equal(t, "done", task.lifecycleSnapshot().Status)
	}
}
