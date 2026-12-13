package server

import (
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// createTestTask keeps the fixture shorthand out of the production Manager API.
func createTestTask(m *Manager, description, goal string, llmProfileID *int64, timeoutSeconds, planHeartbeatSeconds int) (*Task, error) {
	var ids []int64
	if llmProfileID != nil {
		ids = []int64{*llmProfileID}
	}
	return m.CreateTaskWithOptions(description, goal, db.TaskCreateOptions{
		LLMProfileIDs: ids, TimeoutSeconds: timeoutSeconds, PlanHeartbeatSeconds: planHeartbeatSeconds,
	})
}

// Cross-layer tests explicitly initialize a shared pool backed by an isolated
// container. Cleanup releases runtime users before the fixture closes its pool;
// task registries remain private to each fixture.
func newTestManager(t *testing.T, dir, proxyAddr string) (*Manager, error) {
	t.Helper()
	pg := tests.InitSharedTestDB(t)
	if err := pg.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := pg.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	var app Lifetime
	m, err := app.newManager(dir, proxyAddr, pg, &taskruntime.Registry{}, nil)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { app.Shutdown(agent.AbortShutdown) })
	return m, nil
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

func registerTaskForTest(m *Manager, task *Task) {
	m.taskRegistry().Write(func(entries taskruntime.Writer) { entries.Put(task) })
}

// Existing fixtures create tasks without starting the engine. Cleanup uses
// the same storage and registry without installing a live execution barrier.
type DeleteTaskOptions = dto.TaskDeleteOptions

func (m *Manager) DeleteTask(id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	out, err := m.taskStorage().Delete(id, opts)
	if err == nil {
		n, _ := strconv.ParseInt(id, 10, 64)
		m.taskRegistry().Forget(id, n)
	}
	return out, err
}

// Close keeps legacy fixtures using the same shutdown path as cmd/artex.
func (m *Manager) Close() error {
	m.life.Shutdown(agent.AbortShutdown)
	return nil
}
