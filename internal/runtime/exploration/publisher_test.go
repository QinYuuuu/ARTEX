package exploration

import (
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestPublisherActivityFailureCountsDropWithoutBroadcast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := mockdb.NewMockExplorationActivityStore(t)
		publisher := &Publisher{Activities: writer}
		info := dto.TaskInfo{ID: "7", ExplorationID: 70}
		event := dto.ActivityEvent{Kind: "text", Summary: "event"}
		writer.EXPECT().AppendActivity(info.ExplorationID, db.Activity(event)).Return(0, errors.New("write failed")).Times(3)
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
	})
}

func TestPublisherAgentActivityPublishesOnlyAfterCommit(t *testing.T) {
	writer := mockdb.NewMockExplorationActivityStore(t)
	publisher := &Publisher{Activities: writer}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	events, unsubscribe := publisher.Subscribe(info.ID)
	defer unsubscribe()
	node, tokens, seg := int64(10), 20, 0
	record := db.Activity{NodeID: &node, Kind: "result", MainSeg: &seg, InputTokens: &tokens, CreatedAt: time.Unix(15, 42)}
	writer.EXPECT().AppendActivity(info.ExplorationID, record).Run(func(int64, db.Activity) {
		require.Empty(t, events)
	}).Return(123, nil).Once()
	publisher.AgentEmitter(info)(record)
	record.ID = 123
	require.Len(t, events, 1)
	require.Equal(t, record, <-events)
}
