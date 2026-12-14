package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Leave the legacy SQL handle unset so an accidental fallback fails the test.
func bunExploration(t *testing.T) (*DB, ExplorationStore) {
	t.Helper()
	pg, _ := initTestDB(t)
	d := &DB{Operator: pg.Operator}
	id, err := d.CreateExploration("owner's ?0", "探索")
	require.NoError(t, err)
	return d, d.Exploration(id)
}

func TestExplorationStoreIsIndependent(t *testing.T) {
	root := (&DB{}).Exploration(1)
	require.NotImplements(t, (*ExplorationNodeStore)(nil), root)
	require.NotImplements(t, (*ExplorationEdgeStore)(nil), root)
	require.NotImplements(t, (*ExplorationAnchorStore)(nil), root)
	require.NotImplements(t, (*ExplorationActivityStore)(nil), root)
	require.NotImplements(t, (*MainSessionStore)(nil), root)
	require.NotImplements(t, (*TaskConstraintStore)(nil), root)
}

func TestExplorationFlow(t *testing.T) {
	d, _ := initTestDB(t)

	expID, err := d.CreateExploration("test", "拿下测试目标")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID) // cascades nodes/edges/activity
	es := d.ExplorationNodes(expID)

	// goal node + two intents
	goal, err := es.AddGoal(map[string]any{"text": "getadmin", "vulnclass": "authz"}, "human")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := es.AddIntent(map[string]any{"summary": "enumerate endpoints"}, 5, nil, "planner"); err != nil {
		t.Fatal(err)
	}
	i2, err := es.AddIntent(map[string]any{"summary": "test idor"}, 8, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}

	// frontier ordered by priority desc → i2(8) before i1(5)
	fr, err := es.Frontier(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr) != 2 || fr[0].ID != i2 {
		t.Fatalf("frontier order wrong: %+v", fr)
	}

	// atomic claim: first wins, second on same id fails
	ok, err := es.ClaimIntent(i2, "worker-1")
	if err != nil || !ok {
		t.Fatalf("claim i2: ok=%v err=%v", ok, err)
	}
	ok2, _ := es.ClaimIntent(i2, "worker-2")
	if ok2 {
		t.Fatalf("double-claim should fail")
	}

	// finding yields from intent, proves goal
	find, err := es.AddNode("finding", map[string]any{"vulnclass": "idor", "severity": "high"}, 9, "confirmed", "worker-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ExplorationEdges(expID).Link(i2, "yields", find); err != nil {
		t.Fatal(err)
	}
	if err := d.ExplorationEdges(expID).Link(find, "proves", goal); err != nil {
		t.Fatal(err)
	}
	if err := es.SetNodeState(goal, "met"); err != nil {
		t.Fatal(err)
	}

	// lineage: ancestors of the finding traced backward — here {i2, find} joined by
	// the yields edge. The proves→goal edge is DOWNSTREAM (goal must be excluded),
	// and the unrelated intent i1 is not on any path to the finding (excluded too).
	lnNodes, lnEdges, err := d.ExplorationEdges(expID).FindingLineage(find)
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
	id1, err := d.ExplorationActivities(expID).AppendActivity(Activity{Worker: "worker-1", Kind: "tool_use", Tool: "Bash", Summary: "ran curl", Detail: "full output"})
	if err != nil {
		t.Fatal(err)
	}
	items, cursor, err := d.ExplorationActivities(expID).ActivityList(nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || cursor != id1 {
		t.Fatalf("activity list: items=%d cursor=%d", len(items), cursor)
	}
	det, _ := d.ExplorationActivities(expID).ActivityDetail(id1)
	if det != "full output" {
		t.Fatalf("detail want 'full output', got %q", det)
	}
	// incremental: nothing new after cursor
	items2, _, _ := d.ExplorationActivities(expID).ActivityList(nil, cursor, 100)
	if len(items2) != 0 {
		t.Fatalf("incremental poll should be empty, got %d", len(items2))
	}

	// stats
	st, _ := es.Stats()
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
	sourceStore := pg.ExplorationNodes(source.ExplorationID)
	nodeID, err := sourceStore.AddNode(KindFact, map[string]any{"summary": "historical fixture"}, 0, "confirmed", "fixture", nil)
	require.NoError(t, err)
	reader := NewExplorationStoreWithDB(pg, task.ExplorationID)
	sources, err := reader.DirectSources()
	require.NoError(t, err)
	require.Len(t, sources, 1)
	require.Equal(t, source.ID, sources[0].TaskID)
	require.Equal(t, source.ExplorationID, sources[0].ExplorationID)
	require.Equal(t, source.Description, sources[0].Description)
	require.Equal(t, source.Goal, sources[0].Goal)
	require.Equal(t, source.Status, sources[0].Status)
	require.Equal(t, source.ExplorationID, pg.Exploration(sources[0].ExplorationID).ID())
	nodes, err := pg.ExplorationNodes(sources[0].ExplorationID).Nodes(2000)
	require.NoError(t, err)
	found := false
	for _, n := range nodes {
		if n.ID == nodeID {
			found = true
		}
	}
	require.True(t, found)
	// Source sessions share the pool and remain isolated from the owner.
	sourceSession, err := pg.MainSessions(sources[0].ExplorationID).NewMainSession()
	require.NoError(t, err)
	segment, err := pg.MainSessions(source.ExplorationID).CurrentMainSeg()
	require.NoError(t, err)
	require.Equal(t, sourceSession.Seq, segment)
	// A second handle observes writes committed through the original pool.
	activityID, err := pg.ExplorationActivities(task.ExplorationID).AppendActivity(Activity{Kind: "fixture", Summary: "read fixture"})
	require.NoError(t, err)
	second := pg.ExplorationActivities(task.ExplorationID)
	rows, cursor, err := second.ActivityList(nil, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, activityID, cursor)
	detail, err := pg.ExplorationActivities(task.ExplorationID).ActivityDetailWithSources(activityID)
	require.NoError(t, err)
	require.Empty(t, detail)
	sessions, err := pg.MainSessions(task.ExplorationID).ListMainSessions()
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	require.Zero(t, sessions[0].Seq)
	session, err := pg.MainSessions(task.ExplorationID).NewMainSession()
	require.NoError(t, err)
	sessions, err = pg.MainSessions(task.ExplorationID).ListMainSessions()
	require.NoError(t, err)
	require.Equal(t, session.Seq, sessions[0].Seq)
	// Relations are resolved on each call; removed sources are not cached.
	_, err = pg.Exec(`DELETE FROM task_relations WHERE task_id=$1 AND source_task_id=$2`, task.ID, source.ID)
	require.NoError(t, err)
	sources, err = reader.DirectSources()
	require.NoError(t, err)
	require.NotNil(t, sources)
	require.Empty(t, sources)
}

func TestExplorationBunScopedWrites(t *testing.T) {
	d, s := bunExploration(t)
	constraintStore := d.TaskConstraints(s.ID())
	nodeStore := d.ExplorationNodes(s.ID())
	otherID, err := d.CreateExploration("other", "other")
	require.NoError(t, err)
	other := d.TaskConstraints(otherID)
	deny, err := constraintStore.AddConstraint("deny", "first", "")
	require.NoError(t, err)
	allow, err := constraintStore.AddConstraint("allow", "second", "human")
	require.NoError(t, err)
	require.NoError(t, constraintStore.UpdateConstraint(deny, "deny", "owner's ?0"))
	require.EqualError(t, other.UpdateConstraint(deny, "allow", "other"), "约束不存在")
	require.EqualError(t, other.DeleteConstraint(allow), "约束不存在")
	constraints, err := constraintStore.ListConstraints()
	require.NoError(t, err)
	require.Len(t, constraints, 2)
	require.Equal(t, allow, constraints[0].ID)
	require.Equal(t, "owner's ?0", constraints[1].Text)
	require.Equal(t, "system", constraints[1].Origin)
	require.NoError(t, constraintStore.DeleteConstraint(allow))

	goal, err := nodeStore.AddGoal(nil, "human")
	require.NoError(t, err)
	require.NoError(t, nodeStore.SetNodeState(goal, "met"))
	require.EqualError(t, d.ExplorationNodes(otherID).DeleteGoal(goal), "目标不存在")
	counts, err := d.GoalCountsAll()
	require.NoError(t, err)
	require.Equal(t, map[int64]GoalCounts{s.ID(): {Total: 1, Met: 1}}, counts)

	intent, err := nodeStore.AddIntent(nil, 1, nil, "")
	require.NoError(t, err)
	require.NoError(t, nodeStore.SetIntentBlockedReason(intent, IntentBlockedLLMQuota))
	n, err := d.ExplorationNodes(otherID).ReopenIntentsByBlockedReason(IntentBlockedLLMQuota)
	require.NoError(t, err)
	require.Zero(t, n)
	n, err = nodeStore.ReopenIntentsByBlockedReason(IntentBlockedLLMQuota)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	_, err = nodeStore.SoftDeleteIntent(intent, "bad\x00reason")
	require.Error(t, err)
	node, err := nodeStore.GetNode(intent)
	require.NoError(t, err)
	require.NotNil(t, node)
	require.Equal(t, "open", node.State)
	require.Empty(t, node.BlockedReason)
}

func TestExplorationTableStoresIsolateIDs(t *testing.T) {
	d, original := bunExploration(t)
	id, err := d.CreateExploration("other", "other")
	require.NoError(t, err)
	other := d.ExplorationNodes(id)

	asset, err := d.Assets().UpsertRootDomain(UpsertRootDomainReq{Domain: "scope.invalid"})
	require.NoError(t, err)
	intent, err := other.AddIntent(nil, 1, []int64{asset}, "")
	require.NoError(t, err)
	fact, err := other.AddNode(KindFact, nil, 0, "confirmed", "worker", nil)
	require.NoError(t, err)
	require.NoError(t, d.ExplorationEdges(id).Link(intent, RelYields, fact))
	_, err = d.ExplorationActivities(id).AppendActivity(Activity{Kind: "text", NodeID: &intent})
	require.NoError(t, err)
	_, err = d.MainSessions(id).NewMainSession()
	require.NoError(t, err)
	_, err = d.TaskConstraints(id).AddConstraint("allow", "scoped", "human")
	require.NoError(t, err)

	// Check the original handle and a fresh reader for the second exploration.
	for _, tc := range []struct {
		expID int64
		want  int
	}{{original.ID(), 0}, {id, 1}} {
		nodes, err := d.ExplorationNodes(tc.expID).NodesByIDs([]int64{intent})
		require.NoError(t, err)
		require.Len(t, nodes, tc.want)
		edges, err := d.ExplorationEdges(tc.expID).Edges(10)
		require.NoError(t, err)
		require.Len(t, edges, tc.want)
		anchors, err := d.ExplorationAnchors(tc.expID).NodeAssets([]int64{intent})
		require.NoError(t, err)
		require.Len(t, anchors[intent], tc.want)
		steps, _, err := d.ExplorationActivities(tc.expID).ActivityList(nil, 0, 10)
		require.NoError(t, err)
		require.Len(t, steps, tc.want)
		seg, err := d.MainSessions(tc.expID).CurrentMainSeg()
		require.NoError(t, err)
		require.Equal(t, tc.want, seg)
		constraints, err := d.TaskConstraints(tc.expID).ListConstraints()
		require.NoError(t, err)
		require.Len(t, constraints, tc.want)
	}
}
