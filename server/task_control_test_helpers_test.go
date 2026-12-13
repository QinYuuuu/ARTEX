package server

import (
	"testing"

	"github.com/Autumn-27/artex/component"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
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

// taskWithLifecycleForTest seeds the sole runtime state owner before publication.
func taskWithLifecycleForTest(task *Task, state taskruntime.LifecycleSnapshot) *Task {
	task.state.UpdateLifecycle(func(current *taskruntime.LifecycleSnapshot) { *current = state })
	return task
}
