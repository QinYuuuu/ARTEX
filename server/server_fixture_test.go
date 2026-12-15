package server

import (
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

// testServer wires the composition owners around rt exactly as New does, so
// fixtures exercise the same ownership structure as production.
func testServer(rt *Runtime) *Server {
	if rt.taskStore == nil {
		rt.taskStore = &mockdb.MockTaskStore{}
	}
	if rt.registry == nil {
		rt.registry = &taskruntime.Registry{}
	}
	if rt.models == nil {
		rt.models = &llmruntime.Runtime{}
	}
	return &Server{Runtime: rt}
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

// Use a private registry, model runtime and mocked settings without publishing bindings.
func testTaskServer(t *testing.T, rt *Runtime) *Server {
	t.Helper()
	if rt.life == nil {
		rt.life = &Lifetime{}
	}
	s := testServer(rt)
	settings := mockcomponent.NewMockSettings(t)
	settings.EXPECT().Workers().Return(1).Maybe()
	s.initTaskExecution(t.Context(), settings, nil, &llmruntime.TaskExecution{})
	return s
}

func (s *Server) initForTest(cfg *config.Config) error {
	return s.initRuntimeResources(cfg, &llmruntime.ReviewModels{})
}

func (s *Server) bindForTest(t *testing.T) *config.Config {
	t.Helper()
	require.NoError(t, s.initForTest(&config.Config{DataDir: t.TempDir()}))
	t.Cleanup(s.shutdownForTest)
	b := &runtimeBindings{ctx: t.Context()}
	require.NoError(t, b.bind(s))
	return s.runtimeConfig
}
