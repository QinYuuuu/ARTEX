package server

import (
	"net/http/httptest"
	"testing"

	chathandler "github.com/Autumn-27/artex/api/handler/chat"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/stretchr/testify/require"
)

func TestChatHandlerConfigDoesNotInitializeDatabaseAndReleasesBinding(t *testing.T) {
	require.Nil(t, db.GetDB())
	m := &Manager{}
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
	require.Len(t, m.resourceReleases, 1)
	require.NoError(t, m.Close())
	_, err = chatruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chatruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chathandler.New(cfg, s.m.dir)
	require.ErrorContains(t, err, "not initialized")
}
