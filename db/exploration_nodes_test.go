package db

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestNodesPageQueryMatchesID verifies the 播报板 search filters on node id (both
// the bare number and the「#id」form the UI shows) in addition to payload/origin.
func TestNodesPageQueryMatchesID(t *testing.T) {
	d, _ := initTestDB(t)

	expID, err := NewExplorationStoreWithDB(d).Create("test", "id 搜索")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := NewExplorationNodeStoreWithDB(d)

	target, err := es.AddNode(expID, "fact", map[string]any{"summary": "needle-alpha"}, 0, "confirmed", "worker-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := es.AddNode(expID, "fact", map[string]any{"summary": "unrelated-beta"}, 0, "confirmed", "worker-b", nil)
	if err != nil {
		t.Fatal(err)
	}

	onlyTarget := func(label, q string) {
		t.Helper()
		nodes, total, err := es.NodesPage(expID, NodeFilter{Query: q}, 1, 50)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if total != 1 || len(nodes) != 1 || nodes[0].ID != target {
			t.Fatalf("%s: q=%q total=%d nodes=%+v, want single node %d", label, q, total, nodes, target)
		}
	}

	onlyTarget("bare id", fmt.Sprint(target))
	onlyTarget("hash id", "#"+fmt.Sprint(target))
	onlyTarget("payload still works", "needle-alpha")

	// A non-matching numeric id returns nothing (and does not accidentally match other).
	if nodes, total, err := es.NodesPage(expID, NodeFilter{Query: fmt.Sprint(target + other + 1000)}, 1, 50); err != nil {
		t.Fatal(err)
	} else if total != 0 || len(nodes) != 0 {
		t.Fatalf("non-existent id: total=%d nodes=%+v, want empty", total, nodes)
	}
}

// TestIntentListPagination covers the paged worker(intent) list that lets the
// session list reach past the old fixed 300 cap.
func TestIntentListPagination(t *testing.T) {
	d, _ := initTestDB(t)

	expID, err := NewExplorationStoreWithDB(d).Create("test", "意图分页")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := NewExplorationNodeStoreWithDB(d)

	const total = 25
	for range total {
		if _, err := es.AddIntent(expID, map[string]any{"summary": "i"}, 1, nil, "planner"); err != nil {
			t.Fatal(err)
		}
	}
	// Page backward in chunks of 10; expect 10,10,5 and hasMore false on last.
	seen := map[int64]bool{}
	before := int64(0)
	pages := 0
	for {
		items, hasMore, err := es.ListByKindPage(expID, KindIntent, before, 10)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, n := range items {
			if seen[n.ID] {
				t.Fatalf("dup intent %d across pages", n.ID)
			}
			seen[n.ID] = true
		}
		if len(items) == 0 || !hasMore {
			break
		}
		// newest-first within a page → the oldest (smallest id) is last; page older
		// history before it next.
		before = items[len(items)-1].ID
	}
	if len(seen) != total {
		t.Fatalf("paged intents = %d, want %d", len(seen), total)
	}
	if pages < 3 {
		t.Fatalf("expected ≥3 pages for %d items at size 10, got %d", total, pages)
	}
}

func TestIntentPauseResumeAndCancelCleanup(t *testing.T) {
	d, _ := initTestDB(t)

	expID, err := NewExplorationStoreWithDB(d).Create("test", "worker control cleanup")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := NewExplorationNodeStoreWithDB(d)

	assetID, err := NewAssetStoreWithDB(d).UpsertRootDomain(UpsertRootDomainReq{
		Domain: fmt.Sprintf("cancel-intent-%d.invalid", expID),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer deleteAsset(d, assetID)

	otherIntent, err := es.AddIntent(expID, map[string]any{"summary": "keep intent"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	intentID, err := es.AddIntent(expID, map[string]any{"summary": "cancel intent"}, 10, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := es.ClaimIntent(expID, intentID, "worker-control-test"); err != nil || !claimed {
		t.Fatalf("initial claim: claimed=%v err=%v", claimed, err)
	}
	if err := es.SetIntentState(expID, intentID, "paused"); err != nil {
		t.Fatal(err)
	}

	frontier, err := es.Frontier(expID, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range frontier {
		if node.ID == intentID {
			t.Fatalf("paused intent %d must not enter frontier", intentID)
		}
	}
	if claimed, err := es.ClaimIntent(expID, intentID, "worker-while-paused"); err != nil || claimed {
		t.Fatalf("paused intent claim: claimed=%v err=%v", claimed, err)
	}
	if err := es.SetIntentState(expID, intentID, "open"); err != nil {
		t.Fatal(err)
	}
	if claimed, err := es.ClaimIntent(expID, intentID, "worker-after-resume"); err != nil || !claimed {
		t.Fatalf("resumed intent claim: claimed=%v err=%v", claimed, err)
	}
	if err := es.SetIntentState(expID, intentID, "paused"); err != nil {
		t.Fatal(err)
	}

	directFact, err := es.AddNode(expID, "fact", map[string]any{"summary": "remove fact"}, 0, "confirmed", "worker", []int64{assetID})
	if err != nil {
		t.Fatal(err)
	}
	directFinding, err := es.AddNode(expID, "finding", map[string]any{"summary": "remove finding"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	keptFact, err := es.AddNode(expID, "fact", map[string]any{"summary": "keep fact"}, 0, "confirmed", "other-worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	edgeStore := NewExplorationEdgeStoreWithDB(d)
	if err := edgeStore.Link(expID, intentID, RelYields, directFact); err != nil {
		t.Fatal(err)
	}
	if err := edgeStore.Link(expID, intentID, RelYields, directFinding); err != nil {
		t.Fatal(err)
	}
	findingRowID, err := NewFindingStoreWithDB(d).AddFinding(0, directFinding, "test", "cancelled finding", SeverityHigh, "summary", "evidence", "worker", []int64{assetID})
	if err != nil {
		t.Fatal(err)
	}
	activityStore := NewExplorationActivityStoreWithDB(d)
	activityID, err := activityStore.AppendActivity(expID, Activity{NodeID: &intentID, Worker: "worker", Kind: "result", Summary: "remove activity"})
	if err != nil {
		t.Fatal(err)
	}
	keptActivityID, err := activityStore.AppendActivity(expID, Activity{NodeID: &otherIntent, Worker: "other-worker", Kind: "result", Summary: "keep activity"})
	if err != nil {
		t.Fatal(err)
	}

	cleanup, err := es.CancelIntent(expID, intentID)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup.Intents != 1 || cleanup.Facts != 1 || cleanup.Findings != 1 || cleanup.Activities != 1 {
		t.Fatalf("unexpected cleanup counts: %+v", cleanup)
	}
	for _, nodeID := range []int64{intentID, directFact, directFinding} {
		node, err := es.GetNode(expID, nodeID)
		if err != nil {
			t.Fatal(err)
		}
		if node != nil {
			t.Fatalf("node %d survived intent cancellation", nodeID)
		}
	}
	for _, nodeID := range []int64{otherIntent, keptFact} {
		node, err := es.GetNode(expID, nodeID)
		if err != nil || node == nil {
			t.Fatalf("unrelated node %d removed: node=%v err=%v", nodeID, node, err)
		}
	}

	assertCount := func(query string, want int, args ...any) {
		t.Helper()
		var got int
		if err := d.BunDB.DB.QueryRow(query, args...).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("query count=%d, want %d: %s", got, want, query)
		}
	}
	assertCount(`SELECT COUNT(*) FROM findings WHERE id=$1`, 0, findingRowID)
	assertCount(`SELECT COUNT(*) FROM activity WHERE id=$1`, 0, activityID)
	assertCount(`SELECT COUNT(*) FROM activity WHERE id=$1`, 1, keptActivityID)
	assertCount(`SELECT COUNT(*) FROM exploration_edges WHERE exploration_id=$1 AND (src_id=$2 OR dst_id=$2)`, 0, expID, intentID)
	assertCount(`SELECT COUNT(*) FROM exploration_anchors WHERE node_id=$1`, 0, directFact)
	assertCount(`SELECT COUNT(*) FROM assets WHERE id=$1`, 1, assetID)
}

func TestCompareAndSetIntentStateAllowsSingleWinner(t *testing.T) {
	d, _ := initTestDB(t)
	expID, err := NewExplorationStoreWithDB(d).Create("intent CAS", "only one controller wins")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	store := NewExplorationNodeStoreWithDB(d)
	intentID, err := store.AddIntent(expID, map[string]any{"summary": "controlled"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimIntent(expID, intentID, "worker"); err != nil || !claimed {
		t.Fatalf("claim: claimed=%v err=%v", claimed, err)
	}

	const contenders = 12
	var winners atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range contenders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			changed, transitionErr := store.CompareAndSetIntentState(expID, intentID, "running", "paused")
			if transitionErr != nil {
				t.Errorf("transition: %v", transitionErr)
				return
			}
			if changed {
				winners.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := winners.Load(); got != 1 {
		t.Fatalf("CAS winners=%d, want 1", got)
	}
	node, err := store.GetNode(expID, intentID)
	if err != nil || node == nil || node.State != "paused" {
		t.Fatalf("node=%+v err=%v, want paused", node, err)
	}
}

func TestCancelIntentPreservesTokenMeteringWithoutDoubleCount(t *testing.T) {
	d, _ := initTestDB(t)
	expID, err := NewExplorationStoreWithDB(d).Create("cancel token rollup", "preserve consumed tokens")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	store := NewExplorationNodeStoreWithDB(d)
	intentID, err := store.AddIntent(expID, map[string]any{"summary": "cancelled"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimIntent(expID, intentID, "work#1"); err != nil || !claimed {
		t.Fatalf("claim: claimed=%v err=%v", claimed, err)
	}

	baselineDaily, err := NewTokenStoreWithDB(d).Daily(t.Context(), 30)
	if err != nil {
		t.Fatal(err)
	}
	baseline := dailyTokenBuckets(baselineDaily)

	activityStore := NewExplorationActivityStoreWithDB(d)
	appendUsage := func(kind string, at time.Time, input, output, read, write *int) {
		t.Helper()
		activityID, appendErr := activityStore.AppendActivity(expID, Activity{
			NodeID: &intentID, Worker: "work#1", Kind: kind,
			InputTokens: input, OutputTokens: output,
			CacheReadTokens: read, CacheWriteTokens: write,
		})
		if appendErr != nil {
			t.Fatal(appendErr)
		}
		if _, updateErr := d.BunDB.DB.Exec(`UPDATE activity SET created_at=$1 WHERE id=$2`, at, activityID); updateErr != nil {
			t.Fatal(updateErr)
		}
	}
	values := func(input, output, read, write int) (*int, *int, *int, *int) {
		return &input, &output, &read, &write
	}

	now := time.Now().UTC()
	atUTCNoon := func(daysAgo int) time.Time {
		at := now.AddDate(0, 0, -daysAgo)
		return time.Date(at.Year(), at.Month(), at.Day(), 12, 0, 0, 0, time.UTC)
	}
	authoritativeDay := atUTCNoon(6)
	fallbackDay := atUTCNoon(4)
	trailingDay := atUTCNoon(2)

	// Run 1 has an authoritative result; its preceding cumulative frame must not
	// be counted a second time or move usage to the frame's earlier date.
	i, o, r, w := values(100, 100, 100, 100)
	appendUsage("usage", atUTCNoon(7), i, o, r, w)
	i, o, r, w = values(10, 11, 12, 13)
	appendUsage("result", authoritativeDay, i, o, r, w)
	// Run 2 models a legacy failed result that omitted usage. Its fallback belongs
	// to the result's date, not the cumulative frame's date.
	i, o, r, w = values(20, 21, 22, 23)
	appendUsage("usage", atUTCNoon(5), i, o, r, w)
	appendUsage("result", fallbackDay, nil, nil, nil, nil)
	// Run 3 was interrupted before a terminal result was persisted.
	i, o, r, w = values(30, 31, 32, 33)
	appendUsage("usage", trailingDay, i, o, r, w)

	beforeCancelDaily, err := NewTokenStoreWithDB(d).Daily(t.Context(), 30)
	if err != nil {
		t.Fatal(err)
	}
	beforeCancel := dailyTokenBuckets(beforeCancelDaily)
	assertDailyTokenDelta(t, beforeCancel, baseline, authoritativeDay, 10, 11, 12)
	assertDailyTokenDelta(t, beforeCancel, baseline, fallbackDay, 0, 0, 0)
	assertDailyTokenDelta(t, beforeCancel, baseline, trailingDay, 0, 0, 0)

	if err := store.SetIntentState(expID, intentID, "paused"); err != nil {
		t.Fatal(err)
	}
	cleanup, err := store.CancelIntent(expID, intentID)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup.Activities != 5 {
		t.Fatalf("deleted activities=%d, want 5", cleanup.Activities)
	}
	total, err := activityStore.TokenTotal(expID)
	if err != nil {
		t.Fatal(err)
	}
	assertTokenUsage(t, total, 60, 63, 66, 69)
	afterCancelDaily, err := NewTokenStoreWithDB(d).Daily(t.Context(), 30)
	if err != nil {
		t.Fatal(err)
	}
	afterCancel := dailyTokenBuckets(afterCancelDaily)
	assertDailyTokenDelta(t, afterCancel, baseline, authoritativeDay, 10, 11, 12)
	assertDailyTokenDelta(t, afterCancel, baseline, fallbackDay, 20, 21, 22)
	assertDailyTokenDelta(t, afterCancel, baseline, trailingDay, 30, 31, 32)
	assertDailyTokenDelta(t, afterCancel, baseline, now, 0, 0, 0)

	sessions, err := activityStore.TokenStatsBySession(expID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Fatalf("cancelled intent leaked into sessions: %+v", sessions)
	}
	var rollups, datedRollups int
	if err := d.BunDB.DB.QueryRow(`SELECT COUNT(*), COUNT(*) FILTER (
			WHERE metadata->>'token_day'=TO_CHAR(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')
		) FROM activity
		WHERE exploration_id=$1 AND worker='token-ledger' AND kind='result'
		  AND metadata->>'cancelled_intent_id'=$2`, expID, fmt.Sprint(intentID)).Scan(&rollups, &datedRollups); err != nil {
		t.Fatal(err)
	}
	if rollups != 3 || datedRollups != rollups {
		t.Fatalf("token rollups=%d dated=%d, want three correctly dated rows", rollups, datedRollups)
	}
	if _, err := store.CancelIntent(expID, intentID); err == nil {
		t.Fatal("second cancellation unexpectedly succeeded")
	}
	afterRetry, err := activityStore.TokenTotal(expID)
	if err != nil {
		t.Fatal(err)
	}
	assertTokenUsage(t, afterRetry, 60, 63, 66, 69)
	afterRetryDaily, err := NewTokenStoreWithDB(d).Daily(t.Context(), 30)
	if err != nil {
		t.Fatal(err)
	}
	assertDailyTokenBucketsEqual(t, dailyTokenBuckets(afterRetryDaily), afterCancel)
}

func dailyTokenBuckets(items []DailyTokenBucket) map[string]DailyTokenBucket {
	out := make(map[string]DailyTokenBucket, len(items))
	for _, item := range items {
		out[item.Day] = item
	}
	return out
}

func assertDailyTokenDelta(t *testing.T, got, baseline map[string]DailyTokenBucket, at time.Time, input, output, read int) {
	t.Helper()
	day := at.UTC().Format(time.DateOnly)
	actual, initial := got[day], baseline[day]
	if actual.InputTokens-initial.InputTokens != input ||
		actual.OutputTokens-initial.OutputTokens != output ||
		actual.CacheReadTokens-initial.CacheReadTokens != read {
		t.Fatalf("token delta for %s = input:%d output:%d cache-read:%d, want %d/%d/%d",
			day, actual.InputTokens-initial.InputTokens, actual.OutputTokens-initial.OutputTokens,
			actual.CacheReadTokens-initial.CacheReadTokens, input, output, read)
	}
}

func assertDailyTokenBucketsEqual(t *testing.T, got, want map[string]DailyTokenBucket) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("daily token buckets changed after retry: got=%+v want=%+v", got, want)
	}
	for day, expected := range want {
		if actual, ok := got[day]; !ok || actual != expected {
			t.Fatalf("daily token bucket %s changed after retry: got=%+v want=%+v", day, actual, expected)
		}
	}
}

func TestCancelIntentPreservesOutputsYieldedByAnotherIntent(t *testing.T) {
	d, _ := initTestDB(t)
	expID, err := NewExplorationStoreWithDB(d).Create("shared intent output", "preserve shared facts and findings")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	store := NewExplorationNodeStoreWithDB(d)
	first, err := store.AddIntent(expID, map[string]any{"summary": "first"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.AddIntent(expID, map[string]any{"summary": "second"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	fact, err := store.AddNode(expID, KindFact, map[string]any{"text": "shared fact"}, 1, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	finding, err := store.AddNode(expID, KindFinding, map[string]any{"summary": "shared finding"}, 1, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	edgeStore := NewExplorationEdgeStoreWithDB(d)
	for _, intentID := range []int64{first, second} {
		if err := edgeStore.Link(expID, intentID, RelYields, fact); err != nil {
			t.Fatal(err)
		}
		if err := edgeStore.Link(expID, intentID, RelYields, finding); err != nil {
			t.Fatal(err)
		}
	}
	if claimed, err := store.ClaimIntent(expID, first, "work#1"); err != nil || !claimed {
		t.Fatalf("claim: claimed=%v err=%v", claimed, err)
	}
	if err := store.SetIntentState(expID, first, "paused"); err != nil {
		t.Fatal(err)
	}

	cleanup, err := store.CancelIntent(expID, first)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup.Intents != 1 || cleanup.Facts != 0 || cleanup.Findings != 0 {
		t.Fatalf("cleanup=%+v, want only the cancelled intent", cleanup)
	}
	for _, nodeID := range []int64{fact, finding} {
		node, getErr := store.GetNode(expID, nodeID)
		if getErr != nil || node == nil {
			t.Fatalf("shared node %d was removed: node=%+v err=%v", nodeID, node, getErr)
		}
	}
}

// mustIntent / mustNode / mustLink are terse builders for the delete-cascade tests.
func mustIntent(t *testing.T, es ExplorationNodeStore, expID int64, summary string) int64 {
	t.Helper()
	id, err := es.AddIntent(expID, map[string]any{"summary": summary}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustNode(t *testing.T, es ExplorationNodeStore, expID int64, kind, summary string) int64 {
	t.Helper()
	id, err := es.AddNode(expID, kind, map[string]any{"summary": summary}, 1, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustLink(t *testing.T, es ExplorationEdgeStore, expID int64, from int64, rel string, to int64) {
	t.Helper()
	if err := es.Link(expID, from, rel, to); err != nil {
		t.Fatal(err)
	}
}

func gone(t *testing.T, es ExplorationNodeStore, expID int64, id int64) bool {
	t.Helper()
	n, err := es.GetNode(expID, id)
	if err != nil {
		t.Fatal(err)
	}
	return n == nil
}

// TestSoftDeleteIntent 假删除置 deleted + delete_reason,保留节点。
func TestSoftDeleteIntent(t *testing.T) {
	d, _ := initTestDB(t)
	expID, err := NewExplorationStoreWithDB(d).Create("soft delete", "假删除")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := NewExplorationNodeStoreWithDB(d)

	intent := mustIntent(t, es, expID, "待删意图")
	if err := es.SetIntentState(expID, intent, "paused"); err != nil {
		t.Fatal(err)
	}
	summary, err := es.SoftDeleteIntent(expID, intent, "方向判断错误")
	if err != nil {
		t.Fatal(err)
	}
	if summary != "待删意图" {
		t.Fatalf("summary=%q, want 待删意图", summary)
	}
	n, err := es.GetNode(expID, intent)
	if err != nil || n == nil {
		t.Fatalf("intent removed by soft delete: n=%+v err=%v", n, err)
	}
	if n.State != StateIntentDeleted || n.DeleteReason != "方向判断错误" {
		t.Fatalf("state=%q delete_reason=%q, want deleted/方向判断错误", n.State, n.DeleteReason)
	}
	// 待领(open)意图也允许假删除。
	openIntent := mustIntent(t, es, expID, "待领意图")
	if _, err := es.SoftDeleteIntent(expID, openIntent, "方向不需要了"); err != nil {
		t.Fatalf("soft delete open intent: %v", err)
	}
	if n, err := es.GetNode(expID, openIntent); err != nil || n == nil || n.State != StateIntentDeleted {
		t.Fatalf("open intent not soft-deleted: n=%+v err=%v", n, err)
	}

	// 已删除(deleted)等其它状态不能再假删除。
	if _, err := es.SoftDeleteIntent(expID, intent, "再删"); err == nil {
		t.Fatal("soft-deleting an already-deleted intent unexpectedly succeeded")
	}
}

// TestHardDeleteCascadesExclusiveDescendants 真删除沿链路级联删除独占子孙到叶子。
func TestHardDeleteCascadesExclusiveDescendants(t *testing.T) {
	d, _ := initTestDB(t)
	expID, err := NewExplorationStoreWithDB(d).Create("hard cascade", "级联删除")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := NewExplorationNodeStoreWithDB(d)

	// intent1 --yields--> fact1 --derived_from--> intent2 --yields--> fact2(叶子)
	intent1 := mustIntent(t, es, expID, "根意图")
	fact1 := mustNode(t, es, expID, KindFact, "事实1")
	edgeStore := NewExplorationEdgeStoreWithDB(d)
	mustLink(t, edgeStore, expID, intent1, RelYields, fact1)
	intent2 := mustIntent(t, es, expID, "衍生意图")
	mustLink(t, edgeStore, expID, fact1, RelDerivedFrom, intent2)
	fact2 := mustNode(t, es, expID, KindFact, "事实2")
	mustLink(t, edgeStore, expID, intent2, RelYields, fact2)

	cleanup, err := es.CancelIntent(expID, intent1)
	if err != nil {
		t.Fatal(err)
	}
	if cleanup.Intents != 2 || cleanup.Facts != 2 {
		t.Fatalf("cleanup=%+v, want 2 intents / 2 facts", cleanup)
	}
	for _, id := range []int64{intent1, fact1, intent2, fact2} {
		if !gone(t, es, expID, id) {
			t.Fatalf("node %d survived cascade", id)
		}
	}
}

// TestHardDeletePreservesSharedAndGoal 真删除保留共享子孙(还有其它父)与目标。
func TestHardDeletePreservesSharedAndGoal(t *testing.T) {
	d, _ := initTestDB(t)
	expID, err := NewExplorationStoreWithDB(d).Create("hard preserve", "保留共享/目标")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := NewExplorationNodeStoreWithDB(d)

	goal, err := es.AddGoal(expID, map[string]any{"text": "拿下后台"}, "human")
	if err != nil {
		t.Fatal(err)
	}
	// intent1 独占 finding(proves goal),intent1 与 intentX 共享 fact1(fact1 衍生出 intent2)。
	intent1 := mustIntent(t, es, expID, "待删意图")
	intentX := mustIntent(t, es, expID, "旁路意图")
	finding := mustNode(t, es, expID, KindFinding, "漏洞")
	edgeStore := NewExplorationEdgeStoreWithDB(d)
	mustLink(t, edgeStore, expID, intent1, RelYields, finding)
	mustLink(t, edgeStore, expID, finding, RelProves, goal)
	shared := mustNode(t, es, expID, KindFact, "共享事实")
	mustLink(t, edgeStore, expID, intent1, RelYields, shared)
	mustLink(t, edgeStore, expID, intentX, RelYields, shared)
	intent2 := mustIntent(t, es, expID, "由共享事实衍生")
	mustLink(t, edgeStore, expID, shared, RelDerivedFrom, intent2)

	cleanup, err := es.CancelIntent(expID, intent1)
	if err != nil {
		t.Fatal(err)
	}
	// 只删 intent1 与其独占的 finding;shared(有 intentX 父)及其下游 intent2、goal 全保留。
	if cleanup.Intents != 1 || cleanup.Findings != 1 || cleanup.Facts != 0 {
		t.Fatalf("cleanup=%+v, want 1 intent / 1 finding / 0 fact", cleanup)
	}
	if !gone(t, es, expID, intent1) || !gone(t, es, expID, finding) {
		t.Fatal("intent1/finding should be removed")
	}
	for _, id := range []int64{goal, intentX, shared, intent2} {
		if gone(t, es, expID, id) {
			t.Fatalf("node %d was wrongly cascaded", id)
		}
	}
}
