package server

import (
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// testServer wires the composition owners around rt exactly as New does, so
// fixtures exercise the same ownership structure as production.
func testServer(rt *Runtime) *Server {
	s := &Server{Runtime: rt}
	s.TaskCoordinator = &TaskCoordinator{Runtime: rt}
	return s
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
