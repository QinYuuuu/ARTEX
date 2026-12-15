package explorationruntime

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestPublisherActivityFailureCountsDropWithoutBroadcast(t *testing.T) {
	writer := mockcomponent.NewMockActivityWriter(t)
	publisher := &Publisher{Writer: writer}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	event := dto.ActivityEvent{Kind: "text", Summary: "event"}
	writer.EXPECT().Append(info, event).Return(0, errors.New("write failed")).Once()
	events, unsubscribe := publisher.Subscribe(info.ID)
	defer unsubscribe()

	require.Equal(t, event, publisher.Emit(info, event))
	require.Empty(t, events)
	drops, found := publisher.dropCnt.Load(info.ID)
	require.True(t, found)
	require.EqualValues(t, 1, drops.(*atomic.Int64).Load())
	require.NotZero(t, publisher.LastActivity(info.ID))
	publisher.Forget(info.ID)
	require.Zero(t, publisher.LastActivity(info.ID))
	_, found = publisher.dropCnt.Load(info.ID)
	require.False(t, found)
}

func TestPublisherAgentActivityPublishesOnlyAfterCommit(t *testing.T) {
	writer := mockcomponent.NewMockActivityWriter(t)
	publisher := &Publisher{Writer: writer}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	events, unsubscribe := publisher.Subscribe(info.ID)
	defer unsubscribe()
	node, tokens, seg := int64(10), 20, 0
	record := db.Activity{NodeID: &node, Kind: "result", MainSeg: &seg, InputTokens: &tokens, CreatedAt: time.Unix(15, 42)}
	writer.EXPECT().Append(info, dto.ActivityEvent(record)).Run(func(dto.TaskInfo, dto.ActivityEvent) {
		require.Empty(t, events)
	}).Return(123, nil).Once()
	publisher.AgentEmitter(info)(record)
	record.ID = 123
	require.Len(t, events, 1)
	require.Equal(t, record, <-events)
}
