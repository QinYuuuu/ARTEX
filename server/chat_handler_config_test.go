package server

import (
	"testing"

	chathandler "github.com/Autumn-27/artex/api/handler/chat"
	"github.com/Autumn-27/artex/db"
	chatcompat "github.com/Autumn-27/artex/internal/compat/chat"
	dbcompat "github.com/Autumn-27/artex/internal/compat/database"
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

func TestChatHandlerConfigReusesConnectionAndReleasesBinding(t *testing.T) {
	// No connection is opened: construction only borrows the owner's handle.
	pg := &db.DB{}
	m := &Manager{pg: pg}
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	s := &Server{m: m, ctx: t.Context()}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	got, err := dbcompat.Get(cfg)
	require.NoError(t, err)
	require.Same(t, pg, got)
	for range 2 {
		h, err := chathandler.New(cfg)
		require.NoError(t, err)
		require.NotNil(t, h)
		require.NotNil(t, s.Handler())
	}
	require.Len(t, m.sideRequestReleases, 1)
	require.NoError(t, m.Close())
	_, err = chatcompat.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chathandler.New(cfg)
	require.ErrorContains(t, err, "not initialized")
}
