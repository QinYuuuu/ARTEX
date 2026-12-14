package server

import (
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// testServer wires the composition owners around rt exactly as New does, so
// fixtures exercise the same ownership structure as production.
func testServer(rt *Runtime) *Server {
	s := &Server{Runtime: rt}
	s.TaskCoordinator = &TaskCoordinator{Runtime: rt}
	return s
}

func (s *Server) createTaskWithOptions(description, goal string, opts db.TaskCreateOptions) (*Task, error) {
	return s.createTaskWithParent(description, goal, "", opts)
}

// createTestTask keeps the fixture shorthand out of the production API.
func createTestTask(s *Server, description, goal string, llmProfileID *int64, timeoutSeconds, planHeartbeatSeconds int) (*Task, error) {
	var ids []int64
	if llmProfileID != nil {
		ids = []int64{*llmProfileID}
	}
	return s.createTaskWithOptions(description, goal, db.TaskCreateOptions{
		LLMProfileIDs: ids, TimeoutSeconds: timeoutSeconds, PlanHeartbeatSeconds: planHeartbeatSeconds,
	})
}

// newTestServer owns an isolated database and runtime resources. Tests either
// build a local engine or call startTestServer for the full application lifetime.
// The runtime must shut down before the fixture closes its pool.
func newTestServer(t *testing.T, dir, proxyAddr string) *Server {
	t.Helper()
	pg := tests.InitSharedTestDB(t)
	if err := pg.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := pg.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	var app Lifetime
	s := testServer(&Runtime{
		life:      &app,
		models:    &llmruntime.Runtime{},
		registry:  &taskruntime.Registry{},
		pg:        pg,
		assets:    pg.Assets(),
		taskStore: db.NewTaskStoreWithDB(pg),
	})
	if err := s.initRuntimeResources(&config.Config{DataDir: dir, ProxyAddr: proxyAddr}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.shutdownForTest)
	return s
}

// startTestServer publishes the same bindings and starts the same workers as
// production New, without re-initializing the fixture's process resources.
func startTestServer(t *testing.T, s *Server) {
	t.Helper()
	if err := s.startRuntime(t.Context(), &config.Config{SkillDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
}

func registryForTest(tasks map[string]*Task, active string) *taskruntime.Registry {
	registry := &taskruntime.Registry{}
	registry.Write(func(entries taskruntime.Writer) {
		for id, task := range tasks {
			if task.ID == "" {
				task.ID = id
			}
			entries.Put(task)
		}
		entries.SetActive(active)
	})
	return registry
}

func registerTaskForTest(s *Server, task *Task) {
	s.taskRegistry().Write(func(entries taskruntime.Writer) { entries.Put(task) })
}

// deleteTestTask removes fixture rows without starting task execution.
func (s *Server) deleteTestTask(id string, opts dto.TaskDeleteOptions) {
	if _, err := s.taskStorage().Delete(id, opts); err == nil {
		n, _ := parseTaskID(id)
		s.taskRegistry().Forget(id, n)
	}
}

func (s *Server) shutdownForTest() {
	if s.life != nil {
		s.life.Shutdown(agent.AbortShutdown)
	}
}
