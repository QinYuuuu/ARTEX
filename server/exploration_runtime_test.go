package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	explorationhandler "github.com/Autumn-27/artex/api/handler/exploration"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestExplorationRuntimeLifecycleAndActiveTask(t *testing.T) {
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest("1",
		taskWithLifecycleForTest(dto.TaskInfo{ID: "1", ExplorationID: 10, Description: "first"}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{3}}),
		newTestHandle(dto.TaskInfo{ID: "2", ExplorationID: 20}),
	), ctx: t.Context(), engine: newEngine()})
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	h, err := explorationhandler.New(cfg, t.TempDir())
	require.NoError(t, err)
	_, err = explorationhandler.New(cfg, t.TempDir())
	require.NoError(t, err)
	queries, err := taskruntime.LookupQueries(cfg)
	require.NoError(t, err)
	registry, err := taskruntime.Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, s.taskRegistry().Resolve("1"), registry.Resolve("1"))
	task, ok := registry.ResolveExplorationTask("active")
	require.True(t, ok)
	require.Equal(t, dto.ExplorationTask{ID: "1", ExplorationID: 10, Description: "first", SourceTaskIDs: []int64{3}}, task)
	task.SourceTaskIDs[0] = 99
	require.Equal(t, []int64{3}, registry.TaskSources("1"))
	require.True(t, s.taskRegistry().SelectActive("2"))
	task, ok = registry.ResolveExplorationTask("")
	require.True(t, ok)
	require.Equal(t, "2", task.ID)
	require.EqualValues(t, 20, task.ExplorationID)
	require.False(t, queries.IsDeleting("2"))
	s.engine.deleting.Store("2", true)
	require.True(t, queries.IsDeleting("2"))
	require.Len(t, s.life.releases, 1)
	w := httptest.NewRecorder()
	h.NewMainSession(w, httptest.NewRequest(http.MethodPost, "/api/exploration/main-session/new?task=active", nil))
	require.Equal(t, 409, w.Code)
	require.JSONEq(t, `{"error":"任务正在删除，无法新建会话"}`, w.Body.String())
	w = httptest.NewRecorder()
	h.Tokens(w, httptest.NewRequest(http.MethodGet, "/?task=missing", nil))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"workers":[],"sessions":[],"total":{"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0}}`, w.Body.String())
	s.shutdownForTest()
	_, err = taskruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = explorationruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func explorationHandlerForTest(t testing.TB, s *Server) *explorationhandler.Handler {
	t.Helper()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	h, err := explorationhandler.New(cfg, s.dir)
	require.NoError(t, err)
	return h
}

func TestCreateGoalsNilTask(t *testing.T) {
	if got := (testServer(&Runtime{})).createGoals(context.Background(), nil, nil); len(got) != 0 {
		t.Fatalf("nil task produced goals: %+v", got)
	}
}

func TestInheritedActivityDetailAndRelationDeletion(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer s.shutdownForTest()

	source, err := s.createTaskWithOptions("detail source", "source goal", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sourceID := mustTaskID(t, source.TaskID())
	current, err := s.createTaskWithOptions("detail current", "current goal", db.TaskCreateOptions{SourceTaskIDs: []int64{sourceID}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.deleteTestTask(current.TaskID(), dto.TaskDeleteOptions{})
		s.deleteTestTask(source.TaskID(), dto.TaskDeleteOptions{})
	})

	activityStore := db.NewExplorationActivityStoreWithDB(s.pg)
	plannerStep, err := activityStore.AppendActivity(source.Info().ExplorationID, db.Activity{
		Worker: "planner", Kind: "text", Summary: "private planner", Detail: "private planner detail",
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeStore := db.NewExplorationNodeStoreWithDB(s.pg)
	intentID, err := nodeStore.AddIntent(source.Info().ExplorationID, map[string]any{"summary": "completed source work"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := nodeStore.SetIntentState(source.Info().ExplorationID, intentID, "done"); err != nil {
		t.Fatal(err)
	}
	workerStep, err := activityStore.AppendActivity(source.Info().ExplorationID, db.Activity{
		NodeID: &intentID, Worker: "worker", Kind: "result", Summary: "shared result", Detail: "shared worker detail",
	})
	if err != nil {
		t.Fatal(err)
	}

	h, token := newTestRouter(t, s)
	fetchDetail := func(stepID int64) string {
		req := httptest.NewRequest(http.MethodGet,
			fmt.Sprintf("/api/exploration/activity/%d?task=%s", stepID, current.TaskID()), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("activity detail %d: status=%d body=%s", stepID, rec.Code, rec.Body.String())
		}
		var body struct {
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Detail
	}
	if got := fetchDetail(plannerStep); got != "" {
		t.Fatalf("source planner transcript leaked through API: %q", got)
	}
	if got := fetchDetail(workerStep); got != "shared worker detail" {
		t.Fatalf("terminal inherited worker detail missing: %q", got)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/tasks/"+source.TaskID(), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete source: status=%d body=%s", rec.Code, rec.Body.String())
	}
	currentAfter, ok := s.taskRegistry().LookupExact(current.TaskID())
	if !ok || len(currentAfter.SnapshotLifecycle().SourceTaskIDs) != 0 {
		t.Fatalf("deleted source remained in live task DTO state: %+v", currentAfter)
	}
}

func mustTaskID(t *testing.T, raw string) int64 {
	t.Helper()
	var id int64
	if _, err := fmt.Sscan(raw, &id); err != nil || id <= 0 {
		t.Fatalf("bad task id %q: %v", raw, err)
	}
	return id
}
