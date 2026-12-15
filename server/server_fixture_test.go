package server

import (
	"context"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

// testServer wires the composition owners around rt exactly as New does, so
// fixtures exercise the same ownership structure as production.
func testServer(rt *Runtime) *Server {
	if rt.taskStore == nil {
		rt.taskStore = &mockdb.MockTaskStore{}
	}
	return &Server{TaskCoordinator: &TaskCoordinator{Runtime: rt}}
}

func registryForTest(active string, tasks ...taskruntime.Handle) *taskruntime.Registry {
	registry := &taskruntime.Registry{}
	registry.Write(func(entries taskruntime.Writer) {
		for _, task := range tasks {
			entries.Put(task)
		}
		entries.SetActive(active)
	})
	return registry
}

func (s *Server) shutdownForTest() {
	if s.life != nil {
		s.life.Shutdown(agent.AbortShutdown)
	}
}

func newTestHandle(info dto.TaskInfo) taskruntime.Handle {
	return taskWithLifecycleForTest(info, taskruntime.LifecycleSnapshot{})
}

func taskWithLifecycleForTest(info dto.TaskInfo, state taskruntime.LifecycleSnapshot) taskruntime.Handle {
	return taskruntime.NewHandle(info, state, taskruntime.LLMState{}, nil)
}

// Keep admission tests on the already-started path without starting agents.
func startIdleTask(t *testing.T, e *taskruntime.Runs, task taskruntime.Handle) {
	t.Helper()
	require.True(t, e.StartLoops(t.Context(), task, nil, func(ctx context.Context) { <-ctx.Done() }))
	t.Cleanup(func() { e.StopTask(task.TaskID(), nil) })
}

// Use a private registry, model runtime and mocked settings without publishing bindings.
func testTaskServer(t *testing.T, rt *Runtime) *Server {
	t.Helper()
	if rt.life == nil {
		rt.life = &Lifetime{}
	}
	s := testServer(rt)
	settings := mockcomponent.NewMockSettings(t)
	settings.EXPECT().Workers().Return(1).Maybe()
	s.settings = settings
	s.initTaskExecution()
	return s
}
