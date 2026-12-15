package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Leave the legacy SQL handle unset so an accidental fallback fails the test.
func bunExploration(t *testing.T) (*DB, int64) {
	t.Helper()
	pg, _ := initTestDB(t)
	d := &DB{Operator: pg.Operator}
	id, err := NewExplorationStoreWithDB(d).Create("owner's ?0", "探索")
	require.NoError(t, err)
	return d, id
}

func TestExplorationStoreIsIndependent(t *testing.T) {
	root := NewExplorationStoreWithDB(&DB{})
	require.NotImplements(t, (*ExplorationNodeStore)(nil), root)
	require.NotImplements(t, (*ExplorationEdgeStore)(nil), root)
	require.NotImplements(t, (*ExplorationAnchorStore)(nil), root)
	require.NotImplements(t, (*ExplorationActivityStore)(nil), root)
	require.NotImplements(t, (*MainSessionStore)(nil), root)
	require.NotImplements(t, (*TaskConstraintStore)(nil), root)
}

func TestExplorationStoreIsolatesIDs(t *testing.T) {
	pg, _ := initTestDB(t)
	store := NewExplorationStoreWithDB(pg)
	first, err := store.Create("first", "goal one")
	require.NoError(t, err)
	second, err := store.Create("second", "goal two")
	require.NoError(t, err)

	round, err := store.BumpRound(first)
	require.NoError(t, err)
	require.EqualValues(t, 1, round)
	for _, tc := range []struct {
		id                int64
		description, goal string
		round             int64
	}{
		{second, "second", "goal two", 0},
		{first, "first", "goal one", 1},
	} {
		description, goal, err := store.Root(tc.id)
		require.NoError(t, err)
		require.Equal(t, tc.description, description)
		require.Equal(t, tc.goal, goal)
		round, err := store.RoundNo(tc.id)
		require.NoError(t, err)
		require.Equal(t, tc.round, round)
	}
}

func TestExplorationFlow(t *testing.T) {
	d, _ := initTestDB(t)

	expID, err := NewExplorationStoreWithDB(d).Create("test", "拿下测试目标")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID) // cascades nodes/edges/activity
	es := NewExplorationNodeStoreWithDB(d)

	// goal node + two intents
	goal, err := es.AddGoal(expID, map[string]any{"text": "getadmin", "vulnclass": "authz"}, "human")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := es.AddIntent(expID, map[string]any{"summary": "enumerate endpoints"}, 5, nil, "planner"); err != nil {
		t.Fatal(err)
	}
	i2, err := es.AddIntent(expID, map[string]any{"summary": "test idor"}, 8, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}

	// frontier ordered by priority desc → i2(8) before i1(5)
	fr, err := es.Frontier(expID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr) != 2 || fr[0].ID != i2 {
		t.Fatalf("frontier order wrong: %+v", fr)
	}

	// atomic claim: first wins, second on same id fails
	ok, err := es.ClaimIntent(expID, i2, "worker-1")
	if err != nil || !ok {
		t.Fatalf("claim i2: ok=%v err=%v", ok, err)
	}
	ok2, _ := es.ClaimIntent(expID, i2, "worker-2")
	if ok2 {
		t.Fatalf("double-claim should fail")
	}

	// finding yields from intent, proves goal
	find, err := es.AddNode(expID, "finding", map[string]any{"vulnclass": "idor", "severity": "high"}, 9, "confirmed", "worker-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	edgeStore := NewExplorationEdgeStoreWithDB(d)
	if err := edgeStore.Link(expID, i2, "yields", find); err != nil {
		t.Fatal(err)
	}
	if err := edgeStore.Link(expID, find, "proves", goal); err != nil {
		t.Fatal(err)
	}
	if err := es.SetNodeState(expID, goal, "met"); err != nil {
		t.Fatal(err)
	}

	// lineage: ancestors of the finding traced backward — here {i2, find} joined by
	// the yields edge. The proves→goal edge is DOWNSTREAM (goal must be excluded),
	// and the unrelated intent i1 is not on any path to the finding (excluded too).
	lnNodes, lnEdges, err := edgeStore.FindingLineage(expID, find)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]bool{}
	for _, n := range lnNodes {
		got[n.ID] = true
	}
	if len(lnNodes) != 2 || !got[find] || !got[i2] {
		t.Fatalf("lineage nodes: want {i2,find}, got %+v", lnNodes)
	}
	if got[goal] {
		t.Fatalf("lineage must exclude the proved goal (it is downstream of the finding)")
	}
	if len(lnEdges) != 1 || lnEdges[0].From != i2 || lnEdges[0].To != find || lnEdges[0].Rel != "yields" {
		t.Fatalf("lineage edges: want i2-yields->find, got %+v", lnEdges)
	}

	// activity poll by id cursor
	activityStore := NewExplorationActivityStoreWithDB(d)
	id1, err := activityStore.AppendActivity(expID, Activity{Worker: "worker-1", Kind: "tool_use", Tool: "Bash", Summary: "ran curl", Detail: "full output"})
	if err != nil {
		t.Fatal(err)
	}
	items, cursor, err := activityStore.ActivityList(expID, nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || cursor != id1 {
		t.Fatalf("activity list: items=%d cursor=%d", len(items), cursor)
	}
	det, _ := activityStore.ActivityDetail(expID, id1)
	if det != "full output" {
		t.Fatalf("detail want 'full output', got %q", det)
	}
	// incremental: nothing new after cursor
	items2, _, _ := activityStore.ActivityList(expID, nil, cursor, 100)
	if len(items2) != 0 {
		t.Fatalf("incremental poll should be empty, got %d", len(items2))
	}

	// stats
	st, _ := es.Stats(expID)
	if st["intent"] != 2 || st["goal"] != 1 || st["finding"] != 1 {
		t.Fatalf("stats: %+v", st)
	}
}

func TestExplorationStoreSharesPoolAndDirectSources(t *testing.T) {
	pg, _ := initTestDB(t)
	tasks := NewTaskStoreWithDB(pg)
	ancestor, err := tasks.CreateTaskWithOptions("ancestor", "indirect source", TaskCreateOptions{})
	require.NoError(t, err)
	source, err := tasks.CreateTaskWithOptions("source", "query fixture", TaskCreateOptions{SourceTaskIDs: []int64{ancestor.ID}})
	require.NoError(t, err)
	task, err := tasks.CreateTaskWithOptions("current", "query fixture", TaskCreateOptions{SourceTaskIDs: []int64{source.ID}})
	require.NoError(t, err)
	nodeStore := NewExplorationNodeStoreWithDB(pg)
	nodeID, err := nodeStore.AddNode(source.ExplorationID, KindFact, map[string]any{"summary": "historical fixture"}, 0, "confirmed", "fixture", nil)
	require.NoError(t, err)
	reader := NewExplorationStoreWithDB(pg)
	sources, err := reader.DirectSources(task.ExplorationID)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Equal(t, source.ID, sources[0].TaskID)
	require.Equal(t, source.ExplorationID, sources[0].ExplorationID)
	require.Equal(t, source.Description, sources[0].Description)
	require.Equal(t, source.Goal, sources[0].Goal)
	require.Equal(t, source.Status, sources[0].Status)
	sourceTaskID, err := reader.TaskID(sources[0].ExplorationID)
	require.NoError(t, err)
	require.Equal(t, source.ID, sourceTaskID)
	ancestors, err := reader.DirectSources(source.ExplorationID)
	require.NoError(t, err)
	require.Len(t, ancestors, 1)
	require.Equal(t, ancestor.ID, ancestors[0].TaskID)
	nodes, err := nodeStore.Nodes(sources[0].ExplorationID, 2000)
	require.NoError(t, err)
	found := false
	for _, n := range nodes {
		if n.ID == nodeID {
			found = true
		}
	}
	require.True(t, found)
	// Source sessions share the pool and remain isolated from the owner.
	sessionStore := NewMainSessionStoreWithDB(pg)
	sourceSession, err := sessionStore.NewMainSession(sources[0].ExplorationID)
	require.NoError(t, err)
	segment, err := sessionStore.CurrentMainSeg(source.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, sourceSession.Seq, segment)
	// A second handle observes writes committed through the original pool.
	activityID, err := NewExplorationActivityStoreWithDB(pg).AppendActivity(task.ExplorationID, Activity{Kind: "fixture", Summary: "read fixture"})
	require.NoError(t, err)
	second := NewExplorationActivityStoreWithDB(pg)
	rows, cursor, err := second.ActivityList(task.ExplorationID, nil, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, activityID, cursor)
	detail, err := NewExplorationActivityStoreWithDB(pg).ActivityDetailWithSources(task.ExplorationID, activityID)
	require.NoError(t, err)
	require.Empty(t, detail)
	sessions, err := sessionStore.ListMainSessions(task.ExplorationID)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	require.Zero(t, sessions[0].Seq)
	session, err := sessionStore.NewMainSession(task.ExplorationID)
	require.NoError(t, err)
	sessions, err = sessionStore.ListMainSessions(task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, session.Seq, sessions[0].Seq)
	// Relations are resolved on each call; removed sources are not cached.
	_, err = pg.BunDB.DB.Exec(`DELETE FROM task_relations WHERE task_id=$1 AND source_task_id=$2`, task.ID, source.ID)
	require.NoError(t, err)
	sources, err = reader.DirectSources(task.ExplorationID)
	require.NoError(t, err)
	require.NotNil(t, sources)
	require.Empty(t, sources)
}

func TestExplorationBunScopedWrites(t *testing.T) {
	d, expID := bunExploration(t)
	constraintStore := NewTaskConstraintStoreWithDB(d)
	nodeStore := NewExplorationNodeStoreWithDB(d)
	otherID, err := NewExplorationStoreWithDB(d).Create("other", "other")
	require.NoError(t, err)
	deny, err := constraintStore.AddConstraint(expID, "deny", "first", "")
	require.NoError(t, err)
	allow, err := constraintStore.AddConstraint(expID, "allow", "second", "human")
	require.NoError(t, err)
	require.NoError(t, constraintStore.UpdateConstraint(expID, deny, "deny", "owner's ?0"))
	require.EqualError(t, constraintStore.UpdateConstraint(otherID, deny, "allow", "other"), "约束不存在")
	require.EqualError(t, constraintStore.DeleteConstraint(otherID, allow), "约束不存在")
	constraints, err := constraintStore.ListConstraints(expID)
	require.NoError(t, err)
	require.Len(t, constraints, 2)
	require.Equal(t, allow, constraints[0].ID)
	require.Equal(t, "owner's ?0", constraints[1].Text)
	require.Equal(t, "system", constraints[1].Origin)
	require.NoError(t, constraintStore.DeleteConstraint(expID, allow))

	goal, err := nodeStore.AddGoal(expID, nil, "human")
	require.NoError(t, err)
	require.NoError(t, nodeStore.SetNodeState(expID, goal, "met"))
	require.EqualError(t, nodeStore.DeleteGoal(otherID, goal), "目标不存在")
	counts, err := nodeStore.GoalCountsAll()
	require.NoError(t, err)
	require.Equal(t, map[int64]GoalCounts{expID: {Total: 1, Met: 1}}, counts)

	intent, err := nodeStore.AddIntent(expID, nil, 1, nil, "")
	require.NoError(t, err)
	require.NoError(t, nodeStore.SetIntentBlockedReason(expID, intent, IntentBlockedLLMQuota))
	n, err := nodeStore.ReopenIntentsByBlockedReason(otherID, IntentBlockedLLMQuota)
	require.NoError(t, err)
	require.Zero(t, n)
	n, err = nodeStore.ReopenIntentsByBlockedReason(expID, IntentBlockedLLMQuota)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	_, err = nodeStore.SoftDeleteIntent(expID, intent, "bad\x00reason")
	require.Error(t, err)
	node, err := nodeStore.GetNode(expID, intent)
	require.NoError(t, err)
	require.NotNil(t, node)
	require.Equal(t, "open", node.State)
	require.Empty(t, node.BlockedReason)
}

func TestExplorationTableStoresIsolateIDs(t *testing.T) {
	d, originalID := bunExploration(t)
	id, err := NewExplorationStoreWithDB(d).Create("other", "other")
	require.NoError(t, err)
	nodeStore := NewExplorationNodeStoreWithDB(d)
	edgeStore := NewExplorationEdgeStoreWithDB(d)
	anchorStore := NewExplorationAnchorStoreWithDB(d)
	activityStore := NewExplorationActivityStoreWithDB(d)
	sessions := NewMainSessionStoreWithDB(d)
	constraintStore := NewTaskConstraintStoreWithDB(d)

	asset, err := NewAssetStoreWithDB(d).UpsertRootDomain(UpsertRootDomainReq{Domain: "scope.invalid"})
	require.NoError(t, err)
	intent, err := nodeStore.AddIntent(id, nil, 1, []int64{asset}, "")
	require.NoError(t, err)
	fact, err := nodeStore.AddNode(id, KindFact, nil, 0, "confirmed", "worker", nil)
	require.NoError(t, err)
	require.NoError(t, edgeStore.Link(id, intent, RelYields, fact))
	_, err = activityStore.AppendActivity(id, Activity{Kind: "text", NodeID: &intent})
	require.NoError(t, err)
	_, err = sessions.NewMainSession(id)
	require.NoError(t, err)
	_, err = constraintStore.AddConstraint(id, "allow", "scoped", "human")
	require.NoError(t, err)

	// Read both explorations concurrently through the same stores.
	for _, tc := range []struct {
		name  string
		expID int64
		want  int
	}{{"empty", originalID, 0}, {"populated", id, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nodes, err := nodeStore.NodesByIDs(tc.expID, []int64{intent})
			require.NoError(t, err)
			require.Len(t, nodes, tc.want)
			edges, err := edgeStore.Edges(tc.expID, 10)
			require.NoError(t, err)
			require.Len(t, edges, tc.want)
			anchors, err := anchorStore.NodeAssets(tc.expID, []int64{intent})
			require.NoError(t, err)
			require.Len(t, anchors[intent], tc.want)
			steps, _, err := activityStore.ActivityList(tc.expID, nil, 0, 10)
			require.NoError(t, err)
			require.Len(t, steps, tc.want)
			seg, err := sessions.CurrentMainSeg(tc.expID)
			require.NoError(t, err)
			require.Equal(t, tc.want, seg)
			constraints, err := constraintStore.ListConstraints(tc.expID)
			require.NoError(t, err)
			require.Len(t, constraints, tc.want)
		})
	}
}
