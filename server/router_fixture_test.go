package server

import (
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/api/router"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/testutil"
	"github.com/stretchr/testify/require"
)

// Cross-layer tests own their router and signing key independently of Server.
func routerForTest(t testing.TB, s *Server, version string) (http.Handler, string) {
	t.Helper()
	cfg := s.RuntimeConfig()
	key := make([]byte, 32)
	h, err := router.New(&cfg, s.m.dir, version, key)
	require.NoError(t, err)
	token, err := testutil.SignToken(key)
	require.NoError(t, err)
	return h, token
}

func newTestRouter(t *testing.T, m *Manager) (http.Handler, string) {
	t.Helper()
	s, err := New(t.Context(), m, &config.Config{SkillDir: t.TempDir()})
	require.NoError(t, err)
	return routerForTest(t, s, "dev")
}
