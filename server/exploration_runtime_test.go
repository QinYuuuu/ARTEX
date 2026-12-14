package server

import (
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
	pg := &db.DB{}
	s := testServer(&Runtime{life: &Lifetime{}, registry: registryForTest(map[string]*Task{
		"1": taskWithLifecycleForTest(&Task{TaskInfo: dto.TaskInfo{ID: "1", ExplorationID: 10, Description: "first"}, Store: pg.Exploration(10)}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{3}}),
		"2": {TaskInfo: dto.TaskInfo{ID: "2", ExplorationID: 20}, Store: pg.Exploration(20)},
	}, "1"), ctx: t.Context(), engine: newEngine()})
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
