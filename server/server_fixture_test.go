package server

import (
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/api/router"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/component"
	taskcomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/testutil"
	"github.com/stretchr/testify/require"
)

// testServer wires the composition owners around rt exactly as New does, so
// fixtures exercise the same ownership structure as production.
func testServer(rt *Runtime) *Server {
	s := &Server{Runtime: rt}
	s.TaskCoordinator = &TaskCoordinator{Runtime: rt}
	return s
}

func (s *Server) createTaskWithOptions(description, goal string, opts db.TaskCreateOptions) (taskruntime.Handle, error) {
	return s.createTaskWithParent(description, goal, "", opts)
}

// createTestTask keeps the fixture shorthand out of the production API.
func createTestTask(s *Server, description, goal string, llmProfileID *int64, timeoutSeconds, planHeartbeatSeconds int) (taskruntime.Handle, error) {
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
	llmStore := db.NewLLMStoreWithDB(pg)
	if err := llmStore.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := llmStore.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	var app Lifetime
	s := testServer(&Runtime{
		life:      &app,
		models:    &llmruntime.Runtime{},
		registry:  &taskruntime.Registry{},
		pg:        pg,
		assets:    db.NewAssetStoreWithDB(pg),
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

func registerTaskForTest(s *Server, task taskruntime.Handle) {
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

// Cross-layer tests own their router and signing key independently of Server.
func routerForTest(t testing.TB, s *Server, version string) (http.Handler, string) {
	t.Helper()
	cfg := s.RuntimeConfig()
	key := make([]byte, 32)
	h, err := router.New(&cfg, s.dir, version, key)
	require.NoError(t, err)
	token, err := testutil.SignToken(key)
	require.NoError(t, err)
	return h, token
}

func newTestRouter(t *testing.T, s *Server) (http.Handler, string) {
	t.Helper()
	startTestServer(t, s)
	return routerForTest(t, s, "dev")
}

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
