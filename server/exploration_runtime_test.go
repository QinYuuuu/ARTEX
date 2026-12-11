package server

import (
	explorationhandler "github.com/Autumn-27/artex/api/handler/exploration"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/exploration"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExplorationRuntimeLifecycleAndActiveTask(t *testing.T) {
	pg := &db.DB{}
	s := &Server{m: &Manager{taskRuntime: registryForTest(map[string]*Task{
		"1": {ID: "1", Store: pg.Exploration(10)},
		"2": {ID: "2", Store: pg.Exploration(20)},
	}, "1")}, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	for range 2 {
		_, err := explorationhandler.New(cfg, t.TempDir())
		require.NoError(t, err)
	}
	runtime, err := legacy.Get(cfg)
	require.NoError(t, err)
	task, ok := runtime.ResolveTask("active")
	require.True(t, ok)
	require.EqualValues(t, 10, task.ExplorationID)
	require.True(t, s.m.SetActive("2"))
	task, ok = runtime.ResolveTask("")
	require.True(t, ok)
	require.Equal(t, "2", task.ID)
	require.EqualValues(t, 20, task.ExplorationID)
	s.engine = &Engine{}
	require.False(t, runtime.IsDeleting("2"))
	s.engine.deleting.Store("2", true)
	require.True(t, runtime.IsDeleting("2"))
	require.Len(t, s.m.resourceReleases, 1)
	h, err := explorationhandler.New(cfg, t.TempDir())
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.NewMainSession(w, httptest.NewRequest(http.MethodPost, "/api/exploration/main-session/new?task=active", nil))
	require.Equal(t, 409, w.Code)
	require.JSONEq(t, `{"error":"任务正在删除，无法新建会话"}`, w.Body.String())
	w = httptest.NewRecorder()
	h.Tokens(w, httptest.NewRequest(http.MethodGet, "/?task=missing", nil))
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"workers":[],"sessions":[],"total":{"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0}}`, w.Body.String())
	require.NoError(t, s.m.Close())
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func explorationHandlerForTest(t testing.TB, s *Server) *explorationhandler.Handler {
	t.Helper()
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	h, err := explorationhandler.New(cfg, s.m.dir)
	require.NoError(t, err)
	return h
}
