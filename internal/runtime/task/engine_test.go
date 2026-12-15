package task

import (
	"context"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/stretchr/testify/require"
)

func TestEngineActivityUsesCapturedTaskAndExploration(t *testing.T) {
	// A caller can wrap a handle without depending on its private implementation.
	type wrapped struct{ Handle }
	task := &wrapped{newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})}
	other := newTestHandle(dto.TaskInfo{ID: "8", ExplorationID: 80})
	control := &engine{workers: testWorkers()}
	control.Events = &explorationruntime.Publisher{}
	registry := control.runState.Registry
	registry.Write(func(w Writer) { w.Put(task); w.Put(other); w.SetActive("7") })
	store := mockcomponent.NewMockActivityWriter(t)
	store.EXPECT().Append(task.Info(), dto.ActivityEvent{Kind: "text", Summary: "event"}).Return(int64(42), nil).Once()
	control.Events.Writer = store
	events, unsubscribe := control.Events.Subscribe("7")
	defer unsubscribe()
	captured := registry.Resolve("active")
	require.True(t, registry.SelectActive("8"))

	result := control.EmitActivity(captured, Activity{Kind: "text", Summary: "event"})
	require.EqualValues(t, 42, result.Seq)
	require.Len(t, events, 1)
	require.Equal(t, result.Seq, (<-events).ID)
	require.NotZero(t, control.Events.LastActivity("7"))
	require.Zero(t, control.Events.LastActivity("8"))
}

func TestEngineReadyForTaskOverride(t *testing.T) {
	t.Parallel()
	e := &engine{workers: testWorkers(), globalReady: func() bool { return false }}
	if e.Ready() {
		t.Fatal("engine without a global provider must not be globally ready")
	}
	e.Resolve = func(Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("task-specific provider chain must make that task ready")
	}
}

func TestAuthoritativeTaskResolverDoesNotFallBackWhenChainUnavailable(t *testing.T) {
	t.Parallel()
	e := &engine{workers: testWorkers(), globalReady: func() bool { return true }}
	e.Resolve = func(Handle) (*agent.Planner, *agent.Worker) {
		return &agent.Planner{}, &agent.Worker{}
	}
	if !e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("an available authoritative chain should make the task ready")
	}
	e.Resolve = func(Handle) (*agent.Planner, *agent.Worker) {
		return nil, nil
	}
	if e.ReadyForTask(newTestHandle(dto.TaskInfo{ID: "7"})) {
		t.Fatal("unavailable authoritative task chain must not fall back to global provider")
	}
}

func TestControlKeepsPauseCauseAndSharedState(t *testing.T) {
	for _, tc := range []struct {
		cause PauseCause
		want  error
	}{
		{PauseByUser, agent.AbortPausedByUser},
		{PauseByOrchestrator, agent.AbortPausedByOrchestrator},
		{PauseOnReload, agent.AbortPausedOnReload},
	} {
		workers := testWorkers()
		control := &engine{workers: workers}
		ctx := workers.runState.ExecContext(t.Context(), "7")
		control.Pause("7", tc.cause)
		require.True(t, workers.runState.IsPaused("7"))
		require.ErrorIs(t, context.Cause(ctx), tc.want)
		require.Same(t, workers.workControl, control.workControl)
	}
}

func TestSchedulerSharesEngineWithTaskQueries(t *testing.T) {
	pool := testWorkers()
	pool.Events = &explorationruntime.Publisher{}
	pool.Resolve = func(Handle) (*agent.Planner, *agent.Worker) { return nil, nil }
	s := &scheduler{engine: &engine{workers: pool}}
	task := newTestHandle(dto.TaskInfo{ID: "7"})
	pool.Registry.Write(func(w Writer) { w.Put(task) })
	pool.Registry.Read(func(v View) {
		_, writable := v.(Writer)
		require.False(t, writable)
	})

	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := Bind(cfg, pool.Registry, s.Engine())
	require.NoError(t, err)
	t.Cleanup(release)
	_, reader, err := LookupQueries(cfg)
	require.NoError(t, err)
	observation, ok := reader.ResolveTask("7")
	require.True(t, ok)
	execution := s.Engine()
	h, ok := execution.LookupExact("7")
	require.True(t, ok)
	require.Same(t, task, h)
	execution.BeginLLMCall("7")
	require.EqualValues(t, 1, observation.State().ActiveCalls)
	execution.EndLLMCall("7")
	require.Zero(t, observation.State().ActiveCalls)
}
