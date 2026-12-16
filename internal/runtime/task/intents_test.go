package task

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestClaimNextPreservesFrontierOrderAndSkipsLostClaims(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s := &loopResources{Nodes: nodes}
	const expID int64 = 70
	rows := []*db.Node{{ID: 9}, {ID: 5}, {ID: 2, Payload: []byte(`{"summary":"task"}`)}, {ID: 7}}
	mock.InOrder(
		nodes.EXPECT().Frontier(expID, 20).Return(rows, nil).Once(),
		nodes.EXPECT().ClaimIntent(expID, rows[0].ID, "worker").Return(false, nil).Once(),
		nodes.EXPECT().ClaimIntent(expID, rows[1].ID, "worker").Return(false, errors.New("lost claim")).Once(),
		nodes.EXPECT().ClaimIntent(expID, rows[2].ID, "worker").Return(true, nil).Once(),
	)
	require.Equal(t, &dto.WorkerIntent{ID: 2, Payload: rows[2].Payload}, s.claimNext(expID, "worker"))
	nodes.EXPECT().Frontier(expID, 20).Return(nil, errors.New("read failed")).Once()
	require.Nil(t, s.claimNext(expID, "worker"))
}

func TestClaimPausedChecksKindAndConditionalUpdate(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s := &loopResources{Nodes: nodes}
	const expID, id int64 = 70, 2
	failure := errors.New("storage failed")
	nodes.EXPECT().GetNode(expID, id).Return(nil, failure).Once()
	_, err := s.claimPaused(expID, id)
	require.ErrorIs(t, err, failure)
	for _, row := range []*db.Node{nil, {Kind: db.KindGoal}} {
		nodes.EXPECT().GetNode(expID, id).Return(row, nil).Once()
		intent, err := s.claimPaused(expID, id)
		require.Nil(t, intent)
		require.EqualError(t, err, "intent not found")
	}

	node := &db.Node{ID: id, Kind: db.KindIntent, State: "paused", Payload: []byte("{}")}
	nodes.EXPECT().GetNode(expID, id).Return(node, nil).Times(3)
	nodes.EXPECT().CompareAndSetIntentState(expID, id, "paused", "running").Return(false, nil).Once()
	intent, err := s.claimPaused(expID, id)
	require.Nil(t, intent)
	require.ErrorIs(t, err, db.ErrIntentStateConflict)
	require.ErrorContains(t, err, "意图不再是 paused 状态")
	nodes.EXPECT().CompareAndSetIntentState(expID, id, "paused", "running").Return(false, failure).Once()
	_, err = s.claimPaused(expID, id)
	require.ErrorIs(t, err, failure)
	nodes.EXPECT().CompareAndSetIntentState(expID, id, "paused", "running").Return(true, nil).Once()
	intent, err = s.claimPaused(expID, id)
	require.NoError(t, err)
	require.Equal(t, &dto.WorkerIntent{ID: id, Payload: node.Payload}, intent)
	intent.Payload[0] = 'x'
	require.Equal(t, "{}", string(node.Payload))
	require.Equal(t, "paused", node.State)
}

func TestRunningIntentWrites(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s := &loopResources{Nodes: nodes}
	const expID, id int64 = 70, 2
	nodes.EXPECT().CompareAndSetIntentState(expID, id, "running", "open").Return(true, nil).Once()
	require.NoError(t, s.transitionRunning(expID, id, "open"))
	nodes.EXPECT().CompareAndSetIntentState(expID, id, "running", "paused").Return(false, nil).Once()
	err := s.transitionRunning(expID, id, "paused")
	require.ErrorIs(t, err, db.ErrIntentStateConflict)
	require.ErrorContains(t, err, "意图 2 不再是 running 状态")
	failure := errors.New("write failed")
	nodes.EXPECT().CompareAndSetIntentState(expID, id, "running", "done").Return(false, failure).Once()
	require.ErrorIs(t, s.transitionRunning(expID, id, "done"), failure)
	nodes.EXPECT().SetIntentBlockedReason(expID, id, db.IntentBlockedLLMQuota).Return(nil).Once()
	require.NoError(t, s.blockForQuota(expID, id))
}
