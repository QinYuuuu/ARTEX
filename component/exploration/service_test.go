package exploration

import (
	"context"
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestNewRequiresBoundTaskRegistry(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := New(cfg, t.TempDir())
	require.ErrorContains(t, err, "task runtime is not initialized")
}

func testService(t *testing.T) *service {
	t.Helper()
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().ResolveExplorationTask(mock.Anything).Return(dto.ExplorationTask{ID: "1", ExplorationID: 2, Description: "current"}, true)
	return &service{registry: registry}
}

func scopedStore[T any](t *testing.T, stores map[int64]T) func(int64) T {
	t.Helper()
	return func(id int64) T {
		t.Helper()
		store, ok := stores[id]
		require.True(t, ok, "unexpected exploration %d", id)
		return store
	}
}

func TestGraphHidesLiveSourceNodesAndDanglingEdges(t *testing.T) {
	s := testService(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	sourceNodes := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = scopedStore(t, map[int64]db.ExplorationNodeStore{2: nodes, 107: sourceNodes})
	edges := mockdb.NewMockExplorationEdgeStore(t)
	sourceEdges := mockdb.NewMockExplorationEdgeStore(t)
	s.edges = scopedStore(t, map[int64]db.ExplorationEdgeStore{2: edges, 107: sourceEdges})
	root := mockdb.NewMockExplorationStore(t)
	s.store = scopedStore(t, map[int64]db.ExplorationStore{2: root})
	nodes.EXPECT().Nodes(2000).Return([]*db.Node{{ID: 1, Kind: db.KindIntent, State: "running"}}, nil).Once()
	edges.EXPECT().Edges(5000).Return([]db.Edge{}, nil).Once()
	root.EXPECT().DirectSources().Return([]db.TaskSource{{TaskID: 7, ExplorationID: 107}}, nil).Once()
	sourceNodes.EXPECT().Nodes(2000).Return([]*db.Node{{ID: 2, Kind: db.KindIntent, State: "running"}, {ID: 3, Kind: db.KindIntent, State: "done"}, {ID: 4, Kind: db.KindFact, State: "confirmed"}}, nil).Once()
	sourceEdges.EXPECT().Edges(5000).Return([]db.Edge{{From: 2, To: 4}, {From: 3, To: 4, Rel: "yields"}}, nil).Once()
	out, err := s.Graph(t.Context(), "active")
	require.NoError(t, err)
	require.Len(t, out.Nodes, 3)
	require.Equal(t, "1", out.Nodes[0].ID)
	require.False(t, out.Nodes[0].Inherited)
	require.True(t, out.Nodes[1].Inherited)
	require.Equal(t, "7", out.Nodes[1].SourceTaskID)
	require.Equal(t, []dto.ExplorationEdge{{Src: "3", Dst: "4", Rel: "yields"}}, out.Edges)
}

func TestIntentsMergeAndContinuePastLiveSourcePage(t *testing.T) {
	s := testService(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	sourceNodes := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = scopedStore(t, map[int64]db.ExplorationNodeStore{2: nodes, 109: sourceNodes})
	root := mockdb.NewMockExplorationStore(t)
	s.store = scopedStore(t, map[int64]db.ExplorationStore{2: root})
	nodes.EXPECT().ListByKindPage(db.KindIntent, int64(0), 2).Return([]*db.Node{{ID: 7}, {ID: 3}}, false, nil).Once()
	root.EXPECT().DirectSources().Return([]db.TaskSource{{TaskID: 9, ExplorationID: 109}}, nil).Once()
	sourceNodes.EXPECT().ListByKindPage(db.KindIntent, int64(0), 300).Return([]*db.Node{{ID: 10, State: "running"}, {ID: 9, State: "open"}}, true, nil).Once()
	sourceNodes.EXPECT().ListByKindPage(db.KindIntent, int64(9), 300).Return([]*db.Node{{ID: 8, State: "done"}, {ID: 6, State: "stopped"}}, false, nil).Once()
	out, err := s.Intents(t.Context(), dto.ExplorationIntentQuery{Paged: true, Limit: 2})
	require.NoError(t, err)
	require.True(t, out.Paged)
	require.True(t, out.HasMore)
	require.Equal(t, "8", out.Items[0].ID)
	require.Equal(t, "7", out.Items[1].ID)
	require.True(t, out.Items[0].Inherited)
}

func TestInheritedHistoryUsesLocalSnapshotAndTerminalRead(t *testing.T) {
	s := testService(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = scopedStore(t, map[int64]db.ExplorationNodeStore{2: nodes})
	root := mockdb.NewMockExplorationStore(t)
	s.store = scopedStore(t, map[int64]db.ExplorationStore{2: root})
	activity := mockdb.NewMockExplorationActivityStore(t)
	sourceActivity := mockdb.NewMockExplorationActivityStore(t)
	s.activity = scopedStore(t, map[int64]db.ExplorationActivityStore{2: activity, 107: sourceActivity})
	nodes.EXPECT().GetNodeWithSources(int64(11)).Return(&db.Node{ID: 11, Kind: db.KindIntent, State: "done", Inherited: true, SourceTaskID: 7}, nil).Once()
	root.EXPECT().DirectSources().Return([]db.TaskSource{{TaskID: 7, ExplorationID: 107}}, nil).Once()
	activity.EXPECT().ActivityMaxID().Return(int64(99), nil).Once()
	sourceActivity.EXPECT().ActivityPageForTerminalIntent(int64(11), int64(20), 500).Return([]db.Activity{{ID: 10, CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}, true, nil).Once()
	out, err := s.History(t.Context(), dto.ExplorationHistoryQuery{Session: "intent:11", Before: 20, Limit: 900})
	require.NoError(t, err)
	require.EqualValues(t, 99, out.SnapshotCursor)
	require.EqualValues(t, 10, out.EarliestCursor)
	require.True(t, out.HasMore)
	require.Equal(t, "7", out.Items[0].SourceTaskID)
	require.True(t, out.Items[0].Inherited)
	require.Equal(t, "2026-01-01T00:00:00Z", out.Items[0].TS)
}

func TestHistoryRejectsLiveSourceAndResolvesCurrentMain(t *testing.T) {
	s := testService(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = scopedStore(t, map[int64]db.ExplorationNodeStore{2: nodes})
	sessions := mockdb.NewMockMainSessionStore(t)
	s.sessions = scopedStore(t, map[int64]db.MainSessionStore{2: sessions})
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.activity = scopedStore(t, map[int64]db.ExplorationActivityStore{2: activity})

	nodes.EXPECT().GetNodeWithSources(int64(11)).Return(&db.Node{ID: 11, Kind: db.KindIntent, State: "running", Inherited: true, SourceTaskID: 7}, nil).Once()
	_, err := s.History(t.Context(), dto.ExplorationHistoryQuery{Session: "intent:11"})
	require.ErrorContains(t, err, "session not found")
	_, err = s.History(t.Context(), dto.ExplorationHistoryQuery{Session: "main:-1"})
	require.ErrorContains(t, err, "bad session")
	seg := 3
	sessions.EXPECT().CurrentMainSeg().Return(seg, nil).Once()
	activity.EXPECT().ActivityMaxID().Return(int64(20), nil).Once()
	activity.EXPECT().ActivityPage(db.ActivitySessionFilter{Main: true, MainSeg: &seg}, int64(15), 200).Return([]db.Activity{}, false, nil).Once()
	out, err := s.History(t.Context(), dto.ExplorationHistoryQuery{Session: "main", Before: 15, Limit: 200})
	require.NoError(t, err)
	require.NotNil(t, out.Items)
	require.EqualValues(t, 15, out.EarliestCursor)
}

func TestNodesResolveNeighboursAndDegradeAnchorFailures(t *testing.T) {
	s := testService(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = scopedStore(t, map[int64]db.ExplorationNodeStore{2: nodes})
	edges := mockdb.NewMockExplorationEdgeStore(t)
	s.edges = scopedStore(t, map[int64]db.ExplorationEdgeStore{2: edges})
	anchors := mockdb.NewMockExplorationAnchorStore(t)
	s.anchors = scopedStore(t, map[int64]db.ExplorationAnchorStore{2: anchors})
	nodes.EXPECT().NodesPage(db.NodeFilter{}, 1, 20).Return([]*db.Node{{ID: 1}}, 3, nil).Once()
	edges.EXPECT().EdgesTouching([]int64{1}).Return([]db.Edge{{From: 2, To: 1, Rel: "yields"}}, nil).Once()
	nodes.EXPECT().NodesByIDs([]int64{2}).Return([]*db.Node{{ID: 2}}, nil).Once()
	anchors.EXPECT().NodeAssets([]int64{1, 2}).Return(nil, errors.New("anchors unavailable")).Once()
	out, err := s.Nodes(t.Context(), dto.ExplorationNodeQuery{Page: 1, Size: 20})
	require.NoError(t, err)
	require.Equal(t, 3, out.Total)
	require.Equal(t, "2", out.Refs["2"].ID)
	require.NotNil(t, out.Assets)
	require.Empty(t, *out.Assets)
}

func TestTokensUseWholeTaskTotal(t *testing.T) {
	s := testService(t)
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.activity = scopedStore(t, map[int64]db.ExplorationActivityStore{2: activity})
	activity.EXPECT().TokenStatsByWorker().Return([]db.TokenUsage{{Worker: "worker", InputTokens: 2}}, nil).Once()
	activity.EXPECT().TokenStatsBySession().Return([]db.SessionTokenUsage{{Session: "intent:2", InputTokens: 3}}, nil).Once()
	activity.EXPECT().TokenTotal().Return(db.TokenUsage{InputTokens: 7, CacheReadTokens: 4}, nil).Once()
	out, err := s.Tokens(t.Context(), "1")
	require.NoError(t, err)
	require.Equal(t, 7, out.Total.InputTokens)
	require.Equal(t, 4, out.Total.CacheReadTokens)
}

type subscribeFunc func(string) (<-chan db.Activity, func())

func (f subscribeFunc) Subscribe(id string) (<-chan db.Activity, func()) { return f(id) }
func (f subscribeFunc) Publish(string, db.Activity)                      {}

func TestStreamSubscribesBeforeReplayDeduplicatesAndReleases(t *testing.T) {
	s := testService(t)
	activity := mockdb.NewMockExplorationActivityStore(t)
	s.activity = scopedStore(t, map[int64]db.ExplorationActivityStore{2: activity})

	id, other := int64(11), int64(12)
	ch := make(chan db.Activity, 4)
	ch <- db.Activity{ID: 500, NodeID: &id}
	ch <- db.Activity{ID: 501, NodeID: &id}
	ch <- db.Activity{ID: 502, NodeID: &other}
	ch <- db.Activity{ID: 503, NodeID: &id}
	close(ch)
	subscribed, released := false, false
	s.activities = subscribeFunc(func(task string) (<-chan db.Activity, func()) {
		require.Equal(t, "1", task)
		subscribed = true
		return ch, func() { released = true }
	})
	rows := make([]db.Activity, 500)
	for i := range rows {
		rows[i] = db.Activity{ID: int64(i + 1), NodeID: &id}
	}
	activity.EXPECT().ActivityList(&id, int64(0), 500).Run(func(*int64, int64, int) { require.True(t, subscribed) }).Return(rows, int64(500), nil).Once()
	activity.EXPECT().ActivityList(&id, int64(500), 500).Return([]db.Activity{{ID: 501, NodeID: &id}}, int64(501), nil).Once()
	var ids []int64
	flushes := 0
	task, err := s.PrepareStream(t.Context(), "active")
	require.NoError(t, err)
	err = s.Stream(t.Context(), task, dto.ExplorationActivityQuery{Intent: &id}, func(a *dto.Activity) error {
		if a == nil {
			flushes++
		} else {
			ids = append(ids, a.Seq)
		}
		return nil
	})
	require.NoError(t, err)
	require.True(t, released)
	require.Len(t, ids, 502)
	require.EqualValues(t, 503, ids[len(ids)-1])
	require.Equal(t, 1, flushes)
}

func TestStreamReleasesOnFailureAndCancellation(t *testing.T) {
	for _, mode := range []string{"replay", "write", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s := testService(t)
			activity := mockdb.NewMockExplorationActivityStore(t)
			s.activity = scopedStore(t, map[int64]db.ExplorationActivityStore{2: activity})

			released := false
			s.activities = subscribeFunc(func(string) (<-chan db.Activity, func()) { return make(chan db.Activity), func() { released = true } })
			failure := errors.New("failed")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "cancel" {
				cancel()
			} else if mode == "replay" {
				activity.EXPECT().ActivityList(mock.Anything, int64(0), 500).Return(nil, int64(0), failure).Once()
			} else {
				activity.EXPECT().ActivityList(mock.Anything, int64(0), 500).Return([]db.Activity{{ID: 1}}, int64(1), nil).Once()
			}
			task, err := s.PrepareStream(t.Context(), "active")
			require.NoError(t, err)
			err = s.Stream(ctx, task, dto.ExplorationActivityQuery{}, func(*dto.Activity) error { return failure })
			if mode == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.ErrorIs(t, err, failure)
			}
			require.True(t, released)
		})
	}
}

func TestInheritedIntentResultOnlyAllowsHistory(t *testing.T) {
	for _, state := range []string{"done", "blocked", "exhausted", "stopped"} {
		if !inheritedIntentResult(state) {
			t.Errorf("terminal state %q should be inherited history", state)
		}
	}
	for _, state := range []string{"open", "running", ""} {
		if inheritedIntentResult(state) {
			t.Errorf("live state %q must not enter inherited history", state)
		}
	}
}

func TestInheritedGraphSnapshotFiltersLiveIntentsAndEdges(t *testing.T) {
	nodes := []*db.Node{
		{ID: 1, Kind: db.KindFact, State: "confirmed"},
		{ID: 2, Kind: db.KindIntent, State: "running"},
		{ID: 3, Kind: db.KindIntent, State: "done"},
		{ID: 4, Kind: db.KindFinding, State: "confirmed"},
	}
	edges := []db.Edge{
		{From: 1, Rel: db.RelDerivedFrom, To: 2},
		{From: 1, Rel: db.RelDerivedFrom, To: 3},
		{From: 3, Rel: db.RelYields, To: 4},
	}

	gotNodes, gotEdges := inheritedGraphSnapshot(nodes, edges, 77)
	if len(gotNodes) != 3 {
		t.Fatalf("expected fact, terminal intent and finding; got %+v", gotNodes)
	}
	for _, node := range gotNodes {
		if node.ID == 2 {
			t.Fatal("running inherited intent leaked into graph snapshot")
		}
		if !node.Inherited || node.SourceTaskID != 77 {
			t.Fatalf("source provenance missing: %+v", node)
		}
	}
	if len(gotEdges) != 2 {
		t.Fatalf("edge referencing hidden live intent was not removed: %+v", gotEdges)
	}
	for _, edge := range gotEdges {
		if edge.From == 2 || edge.To == 2 {
			t.Fatalf("live intent id leaked through edge: %+v", edge)
		}
	}
}

func TestNewMainSession(t *testing.T) {
	storeErr := errors.New("session insert failed")
	for _, tc := range []struct {
		name     string
		missing  bool
		deleting bool
		storeErr error
		kind     apperrors.Kind
		message  string
	}{
		{name: "success"},
		{name: "missing", missing: true, kind: apperrors.NotFound, message: "task not found"},
		{name: "deleting", deleting: true, kind: apperrors.Conflict, message: "任务正在删除，无法新建会话"},
		{name: "store failure", storeErr: storeErr, message: storeErr.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockMainSessionStore(t)
			if !tc.missing && !tc.deleting {
				store.EXPECT().NewMainSession().Return(db.MainSession{Seq: 3, CreatedAt: time.Date(2026, 12, 11, 9, 10, 11, 123456000, time.FixedZone("CST", 8*60*60))}, tc.storeErr).Once()
			}
			registry := mockruntime.NewMockTaskRegistry(t)
			registry.EXPECT().ResolveExplorationTask("active").Return(dto.ExplorationTask{ID: "7", ExplorationID: 42}, !tc.missing).Once()
			queries := mockruntime.NewMockTaskReader(t)
			if !tc.missing {
				queries.EXPECT().IsDeleting("7").Return(tc.deleting).Once()
			}
			s := &service{
				registry: registry,
				queries:  queries,
				sessions: func(id int64) db.MainSessionStore {
					require.False(t, tc.missing || tc.deleting)
					require.EqualValues(t, 42, id)
					return store
				},
			}
			out, err := s.NewMainSession(t.Context(), "active")
			if tc.message == "" {
				require.NoError(t, err)
				require.Equal(t, dto.ExplorationNewMainSession{Seq: 3, CreatedAt: "2026-12-11T09:10:11+08:00", Current: 3}, out)
			} else {
				require.EqualError(t, err, tc.message)
				if tc.storeErr != nil {
					require.ErrorIs(t, err, tc.storeErr)
				} else {
					var app *apperrors.Error
					require.ErrorAs(t, err, &app)
					require.Equal(t, tc.kind, app.Kind)
				}
			}
		})
	}
}
