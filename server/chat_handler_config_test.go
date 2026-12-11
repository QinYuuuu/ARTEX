package server

import (
	"testing"

	chathandler "github.com/Autumn-27/artex/api/handler/chat"
	"github.com/Autumn-27/artex/db"
	chatcompat "github.com/Autumn-27/artex/internal/compat/chat"
	"github.com/stretchr/testify/require"
)

func chatHandlerForTest(t *testing.T, s *Server) *chathandler.Handler {
	t.Helper()
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	h, err := chathandler.New(cfg)
	require.NoError(t, err)
	return h
}

func TestChatHandlerConfigDoesNotInitializeDatabaseAndReleasesBinding(t *testing.T) {
	require.Nil(t, db.GetDB())
	m := &Manager{}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := &Server{m: m, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	for range 2 {
		h, err := chathandler.New(cfg)
		require.NoError(t, err)
		require.NotNil(t, h)
		require.NotNil(t, s.Handler())
	}
	require.Nil(t, db.GetDB(), "constructing handlers must not initialize a database")
	require.Len(t, m.resourceReleases, 1)
	require.NoError(t, m.Close())
	_, err = chatcompat.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chathandler.New(cfg)
	require.ErrorContains(t, err, "not initialized")
}
