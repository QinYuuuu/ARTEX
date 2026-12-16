package tasks

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestInitializeGoalsReportsPersistedResultsWithoutRewriting(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70, Description: "task", Goal: "original"}
	g := taskGoals{
		nodes: mockdb.NewMockExplorationNodeStore(t),
		edges: mockdb.NewMockExplorationEdgeStore(t),
	}
	goals := []dto.GoalInput{
		{Text: " first "},
		{Text: " \n", VulnClass: "ignored"},
		{Text: "second", VulnClass: "class"},
	}
	require.Equal(t, []string{" first ", "[class] second"}, g.Initialize(info, goals))
}

func TestInitializeGoalsSingleFallback(t *testing.T) {
	failure := errors.New("write failed")
	for _, tc := range []struct {
		name            string
		origin, id      int64
		addErr, linkErr error
	}{
		{name: "linked", origin: 1, id: 2},
		{name: "legacy graph", id: 2},
		{name: "failed insert", origin: 1, addErr: failure},
		{name: "failed link", origin: 1, id: 2, linkErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := dto.TaskInfo{ID: "7", ExplorationID: 70, Goal: "  first / second  "}
			nodes := mockdb.NewMockExplorationNodeStore(t)
			edges := mockdb.NewMockExplorationEdgeStore(t)
			origin := nodes.EXPECT().OriginFactID(info.ExplorationID).Return(tc.origin, nil).Once()
			add := nodes.EXPECT().AddGoal(info.ExplorationID, map[string]any{"text": "first / second"}, "system").Return(tc.id, tc.addErr).Once()
			mock.InOrder(origin, add)
			if tc.origin > 0 && tc.id > 0 {
				edges.EXPECT().Link(info.ExplorationID, tc.origin, db.RelSpawns, tc.id).Return(tc.linkErr).Once().NotBefore(add)
			}
			g := taskGoals{nodes: nodes, edges: edges}
			require.Equal(t, []string{"first / second"}, g.Initialize(info, []dto.GoalInput{{Text: "  "}}))
		})
	}
}

func TestInitializeGoalsSkipsEmptyFallback(t *testing.T) {
	g := taskGoals{
		nodes: mockdb.NewMockExplorationNodeStore(t),
		edges: mockdb.NewMockExplorationEdgeStore(t),
	}
	require.Nil(t, g.Initialize(dto.TaskInfo{Goal: " \t"}, nil))
}
