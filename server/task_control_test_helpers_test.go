package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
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

func newTestHandle(info dto.TaskInfo) taskruntime.Handle {
	return taskWithLifecycleForTest(info, taskruntime.LifecycleSnapshot{})
}

func taskWithLifecycleForTest(info dto.TaskInfo, state taskruntime.LifecycleSnapshot) taskruntime.Handle {
	return taskruntime.NewHandle(info, state, taskruntime.LLMState{}, nil)
}
