package server

import (
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

type activityQueries struct {
	engineQueries
	stores map[int64]db.ExplorationStore
}

func (q activityQueries) Exploration(id int64) db.ExplorationStore { return q.stores[id] }

func TestEngineActivityUsesCapturedTaskAndExploration(t *testing.T) {
	// A caller can wrap a handle without depending on its private implementation.
	type wrapped struct{ taskruntime.Handle }
	task := &wrapped{newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70})}
	other := newTestHandle(dto.TaskInfo{ID: "8", ExplorationID: 80})
	engine := newEngine()
	engine.registry = registryForTest("7", task, other)
	store := mockdb.NewMockExplorationStore(t)
	store.EXPECT().AppendActivity(db.Activity{Kind: "text", Summary: "event"}).Return(int64(42), nil).Once()
	engine.pg = activityQueries{stores: map[int64]db.ExplorationStore{70: store}}
	events, unsubscribe := engine.Broadcaster().Subscribe("7")
	defer unsubscribe()
	captured := engine.registry.Resolve("active")
	require.True(t, engine.registry.SelectActive("8"))

	result := engine.EmitActivity(captured, taskruntime.Activity{Kind: "text", Summary: "event"})
	require.EqualValues(t, 42, result.Seq)
	require.Len(t, events, 1)
	require.Equal(t, result.Seq, (<-events).ID)
	require.NotZero(t, engine.LastActivity("7"))
	require.Zero(t, engine.LastActivity("8"))
}
