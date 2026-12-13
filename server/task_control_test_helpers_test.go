package server

import (
	"testing"

	"github.com/Autumn-27/artex/component"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/stretchr/testify/require"
)

func taskComponentForTest(t *testing.T, s *Server) component.Tasks {
	t.Helper()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	tasks, err := taskcomponent.New(cfg)
	require.NoError(t, err)
	return tasks
}
