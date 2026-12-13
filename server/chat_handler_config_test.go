package server

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	chathandler "github.com/Autumn-27/artex/api/handler/chat"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/stretchr/testify/require"
)

func TestChatHandlerConfigDoesNotInitializeDatabaseAndReleasesBinding(t *testing.T) {
	require.Nil(t, db.GetDB())
	m := &Manager{life: &Lifetime{}}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := &Server{m: m, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	startChatForTest(t, s, "7", nil)
	for _, version := range []string{"dev", "v1.2.3"} {
		h, err := chathandler.New(cfg, s.m.dir)
		require.NoError(t, err)
		require.NotNil(t, h)
		api := s.Handler(version)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest("GET", "/api/health", nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"ok":true,"service":"artex","version":"`+version+`"}`, w.Body.String())
		state, err := chatruntime.Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, &s.chatTurns, state)
		require.True(t, state.Busy("7"))
		execution, err := chatruntime.LookupExecution(cfg)
		require.NoError(t, err)
		require.Equal(t, s.chatExecution(), execution)
	}
	require.Nil(t, db.GetDB(), "constructing handlers must not initialize a database")
	require.Len(t, m.life.releases, 1)
	require.NoError(t, m.Close())
	_, err = chatruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chatruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chathandler.New(cfg, s.m.dir)
	require.ErrorContains(t, err, "not initialized")
}

func TestHTTPBindingsUseCapturedStartupValues(t *testing.T) {
	t.Setenv("ARTEX_BTW_MAX_OUTPUT_TOKENS", "8192")
	t.Setenv("ARTEX_SKILL_DIR", "changed-environment")
	m := &Manager{life: &Lifetime{}}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := &Server{m: m, ctx: t.Context(), skillDir: t.TempDir(),
		configPath: filepath.Join(t.TempDir(), "startup.json"), sideRequestOutputTokens: 2048}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	require.Equal(t, s.skillDir, cfg.SkillDir)
	require.Equal(t, s.configPath, cfg.FilePath)
	require.Equal(t, 2048, cfg.SideRequestOutputTokens)
	require.Empty(t, cfg.Database.DSN, "HTTP bindings must not retain database credentials")
	require.NotEmpty(t, cfg.RuntimeID)
}
