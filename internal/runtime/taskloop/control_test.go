package taskloop

import (
	"context"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestAgentControlActivityUsesCapturedTaskAndExploration(t *testing.T) {
	// A caller can wrap a handle without depending on its private implementation.
	type wrapped struct{ taskruntime.Handle }
	task := &wrapped{newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})}
	other := newTestHandle(dto.TaskInfo{ID: "8", ExplorationID: 80})
	control := testWorkers().TaskControl(nil)
	control.Events = &explorationruntime.Publisher{}
	registry := control.Runs.Registry
	registry.Write(func(w taskruntime.Writer) { w.Put(task); w.Put(other); w.SetActive("7") })
	store := mockcomponent.NewMockActivityWriter(t)
	store.EXPECT().Append(task.Info(), dto.ActivityEvent{Kind: "text", Summary: "event"}).Return(int64(42), nil).Once()
	control.Events.Writer = store
	events, unsubscribe := control.Events.Subscribe("7")
	defer unsubscribe()
	captured := registry.Resolve("active")
	require.True(t, registry.SelectActive("8"))

	result := control.EmitActivity(captured, taskruntime.Activity{Kind: "text", Summary: "event"})
	require.EqualValues(t, 42, result.Seq)
	require.Len(t, events, 1)
	require.Equal(t, result.Seq, (<-events).ID)
	require.NotZero(t, control.Events.LastActivity("7"))
	require.Zero(t, control.Events.LastActivity("8"))
}

func TestReaderReadyForTaskOverride(t *testing.T) {
	t.Parallel()
	e := Reader{GlobalReady: func() bool { return false }}
	if e.Ready() {
		t.Fatal("engine without a global provider must not be globally ready")
	}
	e.Resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("task-specific provider chain must make that task ready")
	}
}

func TestAuthoritativeTaskResolverDoesNotFallBackWhenChainUnavailable(t *testing.T) {
	t.Parallel()
	e := Reader{GlobalReady: func() bool { return true }}
	e.Resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("an available authoritative chain should make the task ready")
	}
	e.Resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
		return nil, nil
	}
	if e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("unavailable authoritative task chain must not fall back to global provider")
	}
}

func TestControlKeepsPauseCauseAndSharedState(t *testing.T) {
	for _, tc := range []struct {
		cause taskruntime.PauseCause
		want  error
	}{
		{taskruntime.PauseByUser, agent.AbortPausedByUser},
		{taskruntime.PauseByOrchestrator, agent.AbortPausedByOrchestrator},
		{taskruntime.PauseOnReload, agent.AbortPausedOnReload},
	} {
		workers := testWorkers()
		control := workers.TaskControl(nil)
		ctx := workers.Runs.ExecContext(t.Context(), "7")
		control.Pause("7", tc.cause)
		require.True(t, workers.Runs.IsPaused("7"))
		require.ErrorIs(t, context.Cause(ctx), tc.want)
		require.Same(t, workers.Control, control.WorkControl)
	}
}
