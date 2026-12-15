package server

import (
	"context"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestAgentControlActivityUsesCapturedTaskAndExploration(t *testing.T) {
	// A caller can wrap a handle without depending on its private implementation.
	type wrapped struct{ taskruntime.Handle }
	task := &wrapped{newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})}
	other := newTestHandle(dto.TaskInfo{ID: "8", ExplorationID: 80})
	control := agentControl{events: &explorationruntime.Publisher{}}
	registry := registryForTest("7", task, other)
	store := mockcomponent.NewMockActivityWriter(t)
	store.EXPECT().Append(task.Info(), dto.ActivityEvent{Kind: "text", Summary: "event"}).Return(int64(42), nil).Once()
	control.events.Writer = store
	events, unsubscribe := control.events.Subscribe("7")
	defer unsubscribe()
	captured := registry.Resolve("active")
	require.True(t, registry.SelectActive("8"))

	result := control.EmitActivity(captured, taskruntime.Activity{Kind: "text", Summary: "event"})
	require.EqualValues(t, 42, result.Seq)
	require.Len(t, events, 1)
	require.Equal(t, result.Seq, (<-events).ID)
	require.NotZero(t, control.events.LastActivity("7"))
	require.Zero(t, control.events.LastActivity("8"))
}

func TestBootstrapAdmissionClearsQueuedPauseBarrier(t *testing.T) {
	s := testTaskServer(t, &Runtime{life: &Lifetime{}})
	defer s.shutdownForTest()
	e := s.runs
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	task := newTestHandle(dto.TaskInfo{ID: "t1"})

	s.ctx = ctx
	e.Pause(task.TaskID(), agent.AbortPausedByUser)

	s.startAdmittedTask(task, "bootstrap")
	if e.IsPaused(task.TaskID()) {
		t.Fatal("bootstrap admission left the queued task behind the pause barrier")
	}
}
