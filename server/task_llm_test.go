package server

import (
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func TestReaderReadyForTaskOverride(t *testing.T) {
	t.Parallel()
	e := taskReader{ready: func() bool { return false }}
	if e.Ready() {
		t.Fatal("engine without a global provider must not be globally ready")
	}
	e.resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("task-specific provider chain must make that task ready")
	}
}

func TestAuthoritativeTaskResolverDoesNotFallBackWhenChainUnavailable(t *testing.T) {
	t.Parallel()
	e := taskReader{ready: func() bool { return true }}
	e.resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("an available authoritative chain should make the task ready")
	}
	e.resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return nil, nil
	}
	if e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("unavailable authoritative task chain must not fall back to global provider")
	}
}
