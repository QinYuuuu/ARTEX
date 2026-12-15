package tasks

import (
	"context"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestGoalsNeedConfirmedAbsenceBeforeInitialization(t *testing.T) {
	nodes := mockdb.NewMockExplorationNodeStore(t)
	g := taskGoals{nodes: nodes}
	for _, tc := range []struct {
		rows []*db.Node
		err  error
		want bool
	}{
		{nil, nil, true},
		{[]*db.Node{{ID: 12}}, nil, false},
		{nil, errors.New("read failed"), false},
	} {
		nodes.EXPECT().ListByKind(int64(70), db.KindGoal, 1).Return(tc.rows, tc.err).Once()
		require.Equal(t, tc.want, g.NeedsInitialization(70))
	}
}

func TestInitializeGoalsReportsPersistedResultsWithoutRewriting(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70, Description: "task", Goal: "original"}
	ctx := t.Context()
	g := taskGoals{
		nodes: mockdb.NewMockExplorationNodeStore(t),
		edges: mockdb.NewMockExplorationEdgeStore(t),
		decompose: func(got context.Context, in dto.TaskInfo) []dto.GoalInput {
			require.Same(t, ctx, got)
			require.Equal(t, info, in)
			return []dto.GoalInput{
				{Text: " first "},
				{Text: " \n", VulnClass: "ignored"},
				{Text: "second", VulnClass: "class"},
			}
		},
	}
	require.Equal(t, []string{" first ", "[class] second"}, g.Initialize(ctx, info))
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
			g := taskGoals{nodes: nodes, edges: edges, decompose: func(context.Context, dto.TaskInfo) []dto.GoalInput {
				return []dto.GoalInput{{Text: "  "}}
			}}
			require.Equal(t, []string{"first / second"}, g.Initialize(t.Context(), info))
		})
	}
}

func TestInitializeGoalsSkipsEmptyFallback(t *testing.T) {
	g := taskGoals{
		nodes:     mockdb.NewMockExplorationNodeStore(t),
		edges:     mockdb.NewMockExplorationEdgeStore(t),
		decompose: func(context.Context, dto.TaskInfo) []dto.GoalInput { return nil },
	}
	require.Nil(t, g.Initialize(t.Context(), dto.TaskInfo{Goal: " \t"}))
}
