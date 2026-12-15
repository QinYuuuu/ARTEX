package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestDeleteFinding verifies删除漏洞 removes both the findings row and its
// originating exploration node (kind='finding').
func TestDeleteFinding(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	tk, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("删除漏洞测试", "目标", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(tk.ID, false, false, false, nil)

	// seed a finding node in the task's exploration graph, then a findings row on it
	es := NewExplorationNodeStoreWithDB(d)
	nodeID, err := es.AddNode(tk.ExplorationID, KindFinding, map[string]any{"summary": "x", "severity": "high"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	findingStore := NewFindingStoreWithDB(d)
	fid, err := findingStore.AddFinding(tk.ID, nodeID, "XSS", "反射型 XSS", "high", "summary", "poc", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}

	n, err := findingStore.DeleteFinding(fid)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("DeleteFinding rows: want 1, got %d", n)
	}
	if f, _ := findingStore.GetFinding(fid); f != nil {
		t.Fatalf("finding row should be gone, got %+v", f)
	}
	var cnt int
	d.QueryRow(`SELECT count(*) FROM exploration_nodes WHERE id=$1`, nodeID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("originating finding node should be deleted, still %d", cnt)
	}

	// deleting a non-existent finding is a no-op (0 rows), not an error
	if n, err := findingStore.DeleteFinding(fid); err != nil || n != 0 {
		t.Fatalf("re-delete: want (0,nil), got (%d,%v)", n, err)
	}
}

// TestFindingsPageAndStats exercises ListFindingsPage (filter/sort/paging) and
// FindingStats against the live dev PG. It tags its rows with a unique vulnclass
// so assertions are isolated from any pre-existing data, and cleans up after.
func TestFindingsPageAndStats(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	const vc = "__test_vc_pagination__"
	// clean any leftovers from a prior aborted run, and clean up on exit
	cleanup := func() { _, _ = d.Exec(`DELETE FROM findings WHERE vulnclass=$1`, vc) }
	cleanup()
	defer cleanup()

	// Seed 6 findings under the marker vulnclass: 1 critical, 3 high, 2 low; 2 pending.
	// The critical row carries a name to verify round-trip.
	seed := []struct {
		sev, status, name string
	}{
		{"critical", "pending", "严重漏洞标题"},
		{"high", "resolved", ""},
		{"high", "resolved", ""},
		{"high", "pending", ""},
		{"low", "resolved", ""},
		{"low", "resolved", ""},
	}
	var ids []int64
	findingStore := NewFindingStoreWithDB(d)
	for i, s := range seed {
		id, err := findingStore.AddFinding(0, 0, vc, s.name, s.sev, "summary", "poc", "tester", nil)
		if err != nil {
			t.Fatalf("AddFinding[%d]: %v", i, err)
		}
		if _, err := findingStore.SetFindingStatus(id, s.status); err != nil {
			t.Fatalf("SetFindingStatus[%d]: %v", i, err)
		}
		ids = append(ids, id)
	}

	// Filter by our vulnclass → exactly the 6 seeded rows, paged 2 per page.
	p1, total, err := findingStore.ListFindingsPage(FindingFilter{VulnClass: vc, Sort: "severity"}, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if total != 6 {
		t.Fatalf("total: want 6, got %d", total)
	}
	if len(p1) != 2 {
		t.Fatalf("page1 size: want 2, got %d", len(p1))
	}
	// severity sort → critical first (with its name round-tripped), then high.
	if p1[0].Severity != "critical" {
		t.Fatalf("severity sort: want critical first, got %q", p1[0].Severity)
	}
	if p1[0].Name != "严重漏洞标题" {
		t.Fatalf("name round-trip: want 严重漏洞标题, got %q", p1[0].Name)
	}
	if p1[1].Severity != "high" {
		t.Fatalf("severity sort: want high second, got %q", p1[1].Severity)
	}

	// Combined filter: vulnclass + status=pending → 2 rows.
	pend, total, err := findingStore.ListFindingsPage(FindingFilter{VulnClass: vc, Status: FindingPending}, 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(pend) != 2 {
		t.Fatalf("pending filter: want 2/2, got %d/%d", total, len(pend))
	}

	// Combined filter: vulnclass + severity=high → 3 rows.
	_, total, err = findingStore.ListFindingsPage(FindingFilter{VulnClass: vc, Severity: "high"}, 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("high filter: want 3, got %d", total)
	}

	// Stats: whole-table, so assert our contribution is reflected (>=) and the
	// marker vulnclass is present.
	st, err := NewStatisticsStoreWithDB(d).FindingStats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Critical < 1 {
		t.Fatalf("stats critical undercount: %+v", st)
	}
	if st.Total < 6 || st.High < 3 || st.Low < 2 || st.Pending < 2 {
		t.Fatalf("stats undercount: %+v", st)
	}
	if !slices.Contains(st.VulnClasses, vc) {
		t.Fatalf("stats vulnclasses missing %q", vc)
	}

	// GetFinding: single-row fetch round-trips id/name/severity.
	one, err := findingStore.GetFinding(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if one == nil || one.ID != ids[0] || one.Severity != "critical" || one.Name != "严重漏洞标题" {
		t.Fatalf("GetFinding mismatch: %+v", one)
	}
	if one.Report != "" {
		t.Fatalf("new finding report should be empty, got %q", one.Report)
	}
	// report column round-trips through GetFinding.
	if _, err := d.Exec(`UPDATE findings SET report=$1 WHERE id=$2`, "# 报告\n正文", ids[0]); err != nil {
		t.Fatal(err)
	}
	if one, _ = findingStore.GetFinding(ids[0]); one.Report != "# 报告\n正文" {
		t.Fatalf("report not read back: %q", one.Report)
	}
	for _, test := range []struct {
		name  string
		query string
		want  int
	}{
		{name: "name", query: "严重漏洞标题", want: 1},
		{name: "summary", query: "summary", want: 6},
		{name: "evidence", query: "poc", want: 6},
		{name: "report", query: "正文", want: 1},
		{name: "case insensitive vulnclass", query: strings.ToUpper(vc), want: 6},
	} {
		t.Run("query_"+test.name, func(t *testing.T) {
			matches, searchTotal, searchErr := findingStore.ListFindingsPage(
				FindingFilter{VulnClass: vc, Query: test.query}, 1, 20,
			)
			if searchErr != nil || searchTotal != test.want || len(matches) != test.want {
				t.Fatalf("query %q: len=%d total=%d err=%v, want %d", test.query, len(matches), searchTotal, searchErr, test.want)
			}
		})
	}
	if _, err := d.Exec(`UPDATE findings SET name=$1 WHERE id=$2`, "literal %_ marker", ids[1]); err != nil {
		t.Fatal(err)
	}
	matches, searchTotal, err := findingStore.ListFindingsPage(FindingFilter{VulnClass: vc, Query: "%_"}, 1, 20)
	if err != nil || searchTotal != 1 || len(matches) != 1 || matches[0].ID != ids[1] {
		t.Fatalf("query wildcards must be literal: matches=%+v total=%d err=%v", matches, searchTotal, err)
	}
	if miss, err := findingStore.GetFinding(-1); err != nil || miss != nil {
		t.Fatalf("GetFinding(-1): want nil,nil got %+v,%v", miss, err)
	}

	// SetFindingSeverity: standalone row updates; 0 rows for unknown id.
	if n, err := findingStore.SetFindingSeverity(ids[0], "high"); err != nil || n != 1 {
		t.Fatalf("SetFindingSeverity: want 1,nil got %d,%v", n, err)
	}
	one, _ = findingStore.GetFinding(ids[0])
	if one.Severity != "high" {
		t.Fatalf("severity not updated: %q", one.Severity)
	}
	if n, err := findingStore.SetFindingSeverity(-1, "low"); err != nil || n != 0 {
		t.Fatalf("SetFindingSeverity(-1): want 0,nil got %d,%v", n, err)
	}
}

func TestListFindingsPageUsesStableIDTieBreaker(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	vc := fmt.Sprintf("__test_finding_stable_page_%d__", time.Now().UnixNano())
	defer d.Exec(`DELETE FROM findings WHERE vulnclass=$1`, vc)
	ids := make([]int64, 0, 7)
	findingStore := NewFindingStoreWithDB(d)
	for i := 0; i < 7; i++ {
		id, addErr := findingStore.AddFinding(0, 0, vc, "", SeverityHigh, fmt.Sprintf("finding %d", i), "", "test", nil)
		if addErr != nil {
			t.Fatalf("AddFinding[%d]: %v", i, addErr)
		}
		ids = append(ids, id)
	}
	sharedCreatedAt := time.Date(2026, time.August, 21, 8, 30, 0, 0, time.UTC)
	if _, err := d.Exec(`UPDATE findings SET created_at=$1 WHERE vulnclass=$2`, sharedCreatedAt, vc); err != nil {
		t.Fatal(err)
	}

	want := make([]int64, len(ids))
	for i := range ids {
		want[i] = ids[len(ids)-1-i]
	}
	for _, sort := range []string{"time", "severity"} {
		t.Run(sort, func(t *testing.T) {
			var got []int64
			for page := 1; page <= 3; page++ {
				items, total, pageErr := findingStore.ListFindingsPage(FindingFilter{VulnClass: vc, Sort: sort}, page, 3)
				if pageErr != nil {
					t.Fatal(pageErr)
				}
				if total != len(ids) {
					t.Fatalf("page %d total=%d, want %d", page, total, len(ids))
				}
				for _, item := range items {
					got = append(got, item.ID)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("same-timestamp pagination was unstable: got=%v want=%v", got, want)
			}
		})
	}
}

func TestFindingGroupsAndUnassignedPaging(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	vc := fmt.Sprintf("__test_finding_groups_%d__", time.Now().UnixNano())
	cleanupFindings := func() { _, _ = d.Exec(`DELETE FROM findings WHERE vulnclass=$1`, vc) }
	defer cleanupFindings()

	taskA, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("group A", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(taskA.ID, false, false, false, nil)
	taskB, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("group B", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(taskB.ID, false, false, false, nil)

	seed := []struct {
		taskID   int64
		severity string
		status   string
	}{
		{taskA.ID, SeverityCritical, FindingPending},
		{taskA.ID, SeverityHigh, FindingResolved},
		{taskB.ID, SeverityLow, FindingPending},
		{0, SeverityMedium, FindingPending},
	}
	findingStore := NewFindingStoreWithDB(d)
	for i, item := range seed {
		id, addErr := findingStore.AddFinding(item.taskID, 0, vc, "", item.severity, fmt.Sprintf("summary %d", i), "", "test", nil)
		if addErr != nil {
			t.Fatalf("AddFinding[%d]: %v", i, addErr)
		}
		if _, setErr := findingStore.SetFindingStatus(id, item.status); setErr != nil {
			t.Fatalf("SetFindingStatus[%d]: %v", i, setErr)
		}
	}
	matchedGroups, matchedGroupTotal, matchedFindingTotal, err := findingStore.ListFindingGroups(
		FindingFilter{VulnClass: vc, Query: "summary 0"}, 1, 10,
	)
	if err != nil || matchedGroupTotal != 1 || matchedFindingTotal != 1 || len(matchedGroups) != 1 ||
		matchedGroups[0].TaskID == nil || *matchedGroups[0].TaskID != taskA.ID {
		t.Fatalf("query-filtered groups: %+v groups=%d findings=%d err=%v",
			matchedGroups, matchedGroupTotal, matchedFindingTotal, err)
	}
	// Retained findings from deleted tasks join the same bucket as findings that
	// were created without any task.
	if _, err := NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(taskB.ID, false, false, false, nil); err != nil {
		t.Fatal(err)
	}

	page, groupTotal, findingTotal, err := findingStore.ListFindingGroups(FindingFilter{VulnClass: vc, Sort: "severity"}, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || groupTotal != 2 || findingTotal != 4 {
		t.Fatalf("page totals: items=%d groups=%d findings=%d", len(page), groupTotal, findingTotal)
	}
	groups, _, _, err := findingStore.ListFindingGroups(FindingFilter{VulnClass: vc}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	var live, unassigned *FindingGroup
	for i := range groups {
		if groups[i].TaskID == nil {
			unassigned = &groups[i]
		} else if *groups[i].TaskID == taskA.ID {
			live = &groups[i]
		}
	}
	if live == nil || live.Count != 2 || live.Critical != 1 || live.High != 1 || live.TaskDescription != "group A" {
		t.Fatalf("live group mismatch: %+v", live)
	}
	if unassigned == nil || unassigned.Count != 2 || unassigned.Medium != 1 || unassigned.Low != 1 {
		t.Fatalf("unassigned group mismatch: %+v", unassigned)
	}
	groupForTask := func(items []FindingGroup, taskID int64) *FindingGroup {
		for i := range items {
			if items[i].TaskID != nil && *items[i].TaskID == taskID {
				return &items[i]
			}
		}
		return nil
	}
	if err := NewTaskStoreWithDB(d).SetPaused(taskA.ID, true); err != nil {
		t.Fatal(err)
	}
	groups, _, _, err = findingStore.ListFindingGroups(FindingFilter{VulnClass: vc}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if group := groupForTask(groups, taskA.ID); group == nil || group.TaskStatus != "paused" {
		t.Fatalf("paused task group status mismatch: %+v", groups)
	}
	if err := NewTaskStoreWithDB(d).SetPaused(taskA.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewTaskStoreWithDB(d).EnqueueTask(taskA.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	groups, _, _, err = findingStore.ListFindingGroups(FindingFilter{VulnClass: vc}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if group := groupForTask(groups, taskA.ID); group == nil || group.TaskStatus != "queued" {
		t.Fatalf("queued task group status mismatch: %+v", groups)
	}
	if err := NewTaskStoreWithDB(d).SetStatus(taskA.ID, "done"); err != nil {
		t.Fatal(err)
	}
	groups, _, _, err = findingStore.ListFindingGroups(FindingFilter{VulnClass: vc}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if group := groupForTask(groups, taskA.ID); group == nil || group.TaskStatus != "done" {
		t.Fatalf("terminal task status must win over queued flag: %+v", groups)
	}

	orphans, total, err := findingStore.ListFindingsPage(FindingFilter{VulnClass: vc, TaskID: FindingUnassignedTask}, 1, 10)
	if err != nil || total != 2 || len(orphans) != 2 {
		t.Fatalf("unassigned page: len=%d total=%d err=%v", len(orphans), total, err)
	}
	maxPage := int(^uint(0) >> 1)
	farFindings, farTotal, err := findingStore.ListFindingsPage(FindingFilter{VulnClass: vc}, maxPage, 200)
	if err != nil || farTotal != len(seed) || len(farFindings) != 0 {
		t.Fatalf("far finding page: len=%d total=%d err=%v", len(farFindings), farTotal, err)
	}
	farGroups, farGroupTotal, farFindingTotal, err := findingStore.ListFindingGroups(FindingFilter{VulnClass: vc}, maxPage, 100)
	if err != nil || farGroupTotal != 2 || farFindingTotal != len(seed) || len(farGroups) != 0 {
		t.Fatalf("far group page: len=%d groups=%d findings=%d err=%v",
			len(farGroups), farGroupTotal, farFindingTotal, err)
	}
	filtered, filteredGroups, filteredFindings, err := findingStore.ListFindingGroups(
		FindingFilter{VulnClass: vc, Status: FindingResolved}, 1, 10,
	)
	if err != nil || filteredGroups != 1 || filteredFindings != 1 || len(filtered) != 1 || filtered[0].High != 1 {
		t.Fatalf("filtered groups: %+v groups=%d findings=%d err=%v", filtered, filteredGroups, filteredFindings, err)
	}
}

func TestAddFindingFollowUpIntent(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("finding follow-up", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(task.ID, false, false, false, nil)
	assetID, err := NewAssetStoreWithDB(d).UpsertRootDomain(UpsertRootDomainReq{
		Domain: fmt.Sprintf("follow-up-%d.example.test", time.Now().UnixNano()),
		TaskID: task.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM assets WHERE id=$1`, assetID)

	store := NewExplorationStoreWithDB(d)
	nodeStore := NewExplorationNodeStoreWithDB(d)
	findingNodeID, err := nodeStore.AddNode(task.ExplorationID, KindFinding, map[string]any{"summary": "source"}, 5, "confirmed", "worker", []int64{assetID})
	if err != nil {
		t.Fatal(err)
	}
	findingID, err := NewFindingStoreWithDB(d).AddFinding(task.ID, findingNodeID, "test", "source", SeverityHigh, "source", "", "worker", []int64{assetID})
	if err != nil {
		t.Fatal(err)
	}

	auditInput := Activity{Worker: "system", Kind: "text", Summary: "人工提交漏洞深入利用意图", Detail: "验证可利用性并形成证据链"}
	otherID, err := store.Create("other", "other")
	require.NoError(t, err)
	_, _, err = store.AddFindingFollowUpIntent(otherID, findingID, findingNodeID, "wrong exploration", auditInput)
	require.ErrorIs(t, err, ErrFindingOriginUnavailable)

	intentID, audit, err := store.AddFindingFollowUpIntent(task.ExplorationID, findingID, findingNodeID, "验证可利用性并形成证据链", auditInput)
	if err != nil {
		t.Fatal(err)
	}
	secondID, _, err := store.AddFindingFollowUpIntent(task.ExplorationID, findingID, findingNodeID, "从另一条路径深入", Activity{
		Worker: "system", Kind: "text", Summary: "人工提交漏洞深入利用意图", Detail: "从另一条路径深入",
	})
	if err != nil {
		t.Fatal(err)
	}
	if secondID == intentID {
		t.Fatal("repeated follow-up submissions must create distinct intents")
	}
	expectedAuditSummary := fmt.Sprintf("%s #%d", auditInput.Summary, intentID)
	if audit.ID <= 0 || audit.NodeID == nil || *audit.NodeID != intentID || audit.CreatedAt.IsZero() || audit.Summary != expectedAuditSummary {
		t.Fatalf("persisted audit mismatch: %+v", audit)
	}
	node, err := nodeStore.GetNode(task.ExplorationID, intentID)
	if err != nil || node == nil {
		t.Fatalf("GetNode: node=%+v err=%v", node, err)
	}
	if node.Kind != KindIntent || node.Priority != 10 || node.State != "open" || node.Origin != "human" {
		t.Fatalf("follow-up intent metadata: %+v", node)
	}
	var anchorCount, edgeCount int
	if err := d.QueryRow(`SELECT COUNT(*) FROM exploration_anchors WHERE node_id=$1 AND asset_id=$2`, intentID, assetID).Scan(&anchorCount); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM exploration_edges
		WHERE exploration_id=$1 AND src_id=$2 AND rel=$3 AND dst_id=$4`,
		task.ExplorationID, findingNodeID, RelDerivedFrom, intentID).Scan(&edgeCount); err != nil {
		t.Fatal(err)
	}
	if anchorCount != 1 || edgeCount != 1 {
		t.Fatalf("follow-up lineage: anchors=%d edges=%d", anchorCount, edgeCount)
	}
	var persistedAuditCount int
	if err := d.QueryRow(`SELECT COUNT(*) FROM activity
		WHERE id=$1 AND exploration_id=$2 AND node_id=$3 AND worker='system' AND summary=$4`,
		audit.ID, task.ExplorationID, intentID, expectedAuditSummary).Scan(&persistedAuditCount); err != nil {
		t.Fatal(err)
	}
	if persistedAuditCount != 1 {
		t.Fatalf("atomic audit count=%d, want 1", persistedAuditCount)
	}

	var nodesBefore, activitiesBefore int
	if err := d.QueryRow(`SELECT COUNT(*) FROM exploration_nodes WHERE exploration_id=$1`, task.ExplorationID).Scan(&nodesBefore); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM activity WHERE exploration_id=$1`, task.ExplorationID).Scan(&activitiesBefore); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AddFindingFollowUpIntent(task.ExplorationID, findingID, findingNodeID, "must roll back", Activity{
		Worker: "system", Kind: "text", Summary: "invalid audit", Metadata: json.RawMessage(`{`),
	}); err == nil {
		t.Fatal("invalid activity metadata should fail the transaction")
	}
	var nodesAfter, activitiesAfter int
	if err := d.QueryRow(`SELECT COUNT(*) FROM exploration_nodes WHERE exploration_id=$1`, task.ExplorationID).Scan(&nodesAfter); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM activity WHERE exploration_id=$1`, task.ExplorationID).Scan(&activitiesAfter); err != nil {
		t.Fatal(err)
	}
	if nodesAfter != nodesBefore || activitiesAfter != activitiesBefore {
		t.Fatalf("activity failure did not roll back graph: nodes %d->%d activities %d->%d",
			nodesBefore, nodesAfter, activitiesBefore, activitiesAfter)
	}

	if _, err := d.Exec(`DELETE FROM exploration_nodes WHERE id=$1`, findingNodeID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AddFindingFollowUpIntent(task.ExplorationID, findingID, findingNodeID, "should fail", auditInput); !errors.Is(err, ErrFindingOriginUnavailable) {
		t.Fatalf("missing source node: want ErrFindingOriginUnavailable, got %v", err)
	}
}

// cleanupTreeFixtures 删除一个用例造出来的资产与发现。必须用 defer 注册(而不是
// t.Cleanup):t.Cleanup 跑在测试函数返回之后,那时 defer d.Close() 已经把连接关了,
// 清理会静默失败并把脏数据留在共享开发库里。
func cleanupTreeFixtures(d *DB, taskID int64, rootDomains ...string) {
	d.Exec(`DELETE FROM assets WHERE root_domain = ANY($1::text[])`, rootDomains) //nolint:errcheck
	NewFindingStoreWithDB(d).DeleteFindingsByTask(taskID)                         //nolint:errcheck
}

// seedTreeAsset inserts one asset row.
func seedTreeAsset(t *testing.T, d *DB, kind string, cols map[string]any) int64 {
	t.Helper()
	names := []string{"type"}
	values := []any{kind}
	placeholders := []string{"$1"}
	for k, v := range cols {
		values = append(values, v)
		names = append(names, k)
		placeholders = append(placeholders, "$"+strconv.Itoa(len(values)))
	}
	q := "INSERT INTO assets(" + strings.Join(names, ",") + ") VALUES (" +
		strings.Join(placeholders, ",") + ") RETURNING id"
	var id int64
	if err := d.QueryRow(q, values...).Scan(&id); err != nil {
		t.Fatalf("seed %s asset: %v", kind, err)
	}
	return id
}

func nodeByKey(tree *FindingAssetTree, key string) *FindingAssetNode {
	for i := range tree.Nodes {
		if tree.Nodes[i].Key == key {
			return &tree.Nodes[i]
		}
	}
	return nil
}

// TestBuildFindingAssetTree covers the whole shape of the「按资产」tree: the
// root→subdomain→service→endpoint chain gets rebuilt from a finding that only
// points at the leaf, ancestors aggregate their subtree, assets without any
// finding stay out, and a finding whose asset row is gone lands in the
// unassigned bucket.
func TestBuildFindingAssetTree(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	tk, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("资产树测试", "目标", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(tk.ID, false, false, false, nil)

	const root = "tree-test.example"
	const sub = "api.tree-test.example"
	defer cleanupTreeFixtures(d, tk.ID, root)
	rootID := seedTreeAsset(t, d, "root_domain", map[string]any{"domain": root, "root_domain": root})
	subID := seedTreeAsset(t, d, "subdomain", map[string]any{"domain": sub, "root_domain": root})
	svcID := seedTreeAsset(t, d, "service", map[string]any{
		"domain": sub, "root_domain": root, "url": "https://" + sub, "port": 443, "service_type": "http",
	})
	epID := seedTreeAsset(t, d, "endpoint", map[string]any{
		"domain": sub, "root_domain": root, "url": "https://" + sub + "/admin", "port": 443, "method": "GET",
	})
	// 同域名下另一个服务,不挂任何发现 —— 不应出现在树里。
	seedTreeAsset(t, d, "service", map[string]any{
		"domain": sub, "root_domain": root, "url": "http://" + sub + ":8080", "port": 8080, "service_type": "http",
	})

	// 只把发现挂在最深的 endpoint 上,祖先链要靠构树自己补出来。
	findingStore := NewFindingStoreWithDB(d)
	if _, err := findingStore.AddFinding(tk.ID, 0, "XSS", "反射型 XSS", "high", "s", "e", "w", []int64{epID}); err != nil {
		t.Fatal(err)
	}
	// 直接挂在服务上的一条,用来验证 Self 与 Total 的区别。
	if _, err := findingStore.AddFinding(tk.ID, 0, "Info", "信息泄露", "low", "s", "e", "w", []int64{svcID}); err != nil {
		t.Fatal(err)
	}
	// 资产行不存在(已删除资产)→ 未关联桶。
	if _, err := findingStore.AddFinding(tk.ID, 0, "Misc", "孤儿", "medium", "s", "e", "w", []int64{999000111}); err != nil {
		t.Fatal(err)
	}

	tree, err := findingStore.BuildFindingAssetTree(FindingFilter{TaskID: strconv.FormatInt(tk.ID, 10)})
	if err != nil {
		t.Fatal(err)
	}
	if tree.FindingTotal != 3 {
		t.Fatalf("finding_total: want 3, got %d", tree.FindingTotal)
	}

	rootNode := nodeByKey(tree, assetKey(rootID))
	subNode := nodeByKey(tree, assetKey(subID))
	svcNode := nodeByKey(tree, assetKey(svcID))
	epNode := nodeByKey(tree, assetKey(epID))
	for name, n := range map[string]*FindingAssetNode{
		"root": rootNode, "subdomain": subNode, "service": svcNode, "endpoint": epNode,
	} {
		if n == nil {
			t.Fatalf("%s node missing from tree", name)
		}
	}

	// 父子链:endpoint → service → subdomain → root_domain。
	if epNode.Parent != svcNode.Key {
		t.Errorf("endpoint parent: want %s, got %s", svcNode.Key, epNode.Parent)
	}
	if svcNode.Parent != subNode.Key {
		t.Errorf("service parent: want %s, got %s", subNode.Key, svcNode.Parent)
	}
	if subNode.Parent != rootNode.Key {
		t.Errorf("subdomain parent: want %s, got %s", rootNode.Key, subNode.Parent)
	}
	if rootNode.Parent != "" {
		t.Errorf("root parent: want top level, got %s", rootNode.Parent)
	}

	// 聚合:根域名两条(endpoint 的 high + service 的 low),service 自身一条、子树两条。
	if rootNode.Total != 2 || rootNode.High != 1 || rootNode.Low != 1 {
		t.Errorf("root totals: want 2/high1/low1, got %d/high%d/low%d", rootNode.Total, rootNode.High, rootNode.Low)
	}
	if rootNode.Self != 0 {
		t.Errorf("root self: want 0 (只是祖先), got %d", rootNode.Self)
	}
	if svcNode.Total != 2 || svcNode.Self != 1 {
		t.Errorf("service total/self: want 2/1, got %d/%d", svcNode.Total, svcNode.Self)
	}
	if epNode.Total != 1 || epNode.Self != 1 {
		t.Errorf("endpoint total/self: want 1/1, got %d/%d", epNode.Total, epNode.Self)
	}

	// 没有发现的兄弟服务不进树。
	for _, n := range tree.Nodes {
		if n.Label == "http://"+sub+":8080" {
			t.Errorf("asset without findings should be hidden: %+v", n)
		}
	}

	// 未关联桶收下那条指向已删资产的发现。
	none := nodeByKey(tree, FindingUnassignedAsset)
	if none == nil || none.Total != 1 || none.Medium != 1 {
		t.Fatalf("unassigned bucket: want 1 medium, got %+v", none)
	}
}

// TestFindingAssetScopeFilter verifies选中一个节点 narrows the findings list to
// that node's whole subtree, and that the unassigned sentinel works too.
func TestFindingAssetScopeFilter(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	tk, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("资产筛选测试", "目标", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer NewTaskStoreWithDB(d).DeleteTaskCascadePrepared(tk.ID, false, false, false, nil)

	const root = "scope-test.example"
	const sub = "api.scope-test.example"
	const other = "other-scope-test.example"
	defer cleanupTreeFixtures(d, tk.ID, root, other)
	rootID := seedTreeAsset(t, d, "root_domain", map[string]any{"domain": root, "root_domain": root})
	subID := seedTreeAsset(t, d, "subdomain", map[string]any{"domain": sub, "root_domain": root})
	otherID := seedTreeAsset(t, d, "root_domain", map[string]any{"domain": other, "root_domain": other})

	findingStore := NewFindingStoreWithDB(d)
	if _, err := findingStore.AddFinding(tk.ID, 0, "A", "子域名上的", "high", "s", "e", "w", []int64{subID}); err != nil {
		t.Fatal(err)
	}
	if _, err := findingStore.AddFinding(tk.ID, 0, "B", "别的根域名上的", "high", "s", "e", "w", []int64{otherID}); err != nil {
		t.Fatal(err)
	}
	if _, err := findingStore.AddFinding(tk.ID, 0, "C", "没有资产的", "high", "s", "e", "w", nil); err != nil {
		t.Fatal(err)
	}
	// 指向已删除资产的发现,和 asset_ids 为空的一样属于「未关联」——树的桶收下它,
	// 列表筛选也必须查得出来,两处口径不一致会让桶上的数字大于点开后的条数。
	if _, err := findingStore.AddFinding(tk.ID, 0, "D", "资产已删除", "high", "s", "e", "w", []int64{999000333}); err != nil {
		t.Fatal(err)
	}

	base := FindingFilter{TaskID: strconv.FormatInt(tk.ID, 10)}
	cases := []struct {
		name  string
		scope string
		want  int
	}{
		{"整棵子树", assetKey(rootID), 1},      // 根域名下只有子域名那条
		{"叶子节点", assetKey(subID), 1},       // 子域名自身
		{"另一棵树", assetKey(otherID), 1},     // 互不串味
		{"未关联", FindingUnassignedAsset, 2}, // asset_ids 为空的 + 指向已删资产的
		{"不存在的节点", "a:999000222", 0},       // 当前筛选下没有该节点 → 空结果,不是不过滤
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			f.AssetScope = tc.scope
			items, total, err := findingStore.ListFindingsPage(f, 1, 50)
			if err != nil {
				t.Fatal(err)
			}
			if total != tc.want || len(items) != tc.want {
				t.Fatalf("scope %s: want %d findings, got total=%d items=%d", tc.scope, tc.want, total, len(items))
			}
		})
	}

	// 不带 scope 时四条都在。
	if _, total, err := findingStore.ListFindingsPage(base, 1, 50); err != nil || total != 4 {
		t.Fatalf("unscoped: want 4, got %d (%v)", total, err)
	}

	// 树上未关联桶的计数必须与点开后查到的条数一致 —— 这正是两处口径分家时会崩的断言。
	tree, err := findingStore.BuildFindingAssetTree(base)
	if err != nil {
		t.Fatal(err)
	}
	none := nodeByKey(tree, FindingUnassignedAsset)
	if none == nil || none.Total != 2 {
		t.Fatalf("unassigned bucket count: want 2, got %+v", none)
	}
}

func TestFindingStoreMirrorsEditsAndDeletesOriginAtomically(t *testing.T) {
	pg, _ := initTestDB(t)
	tasks := NewTaskStoreWithDB(pg)
	task, err := tasks.CreateTaskWithOptions("fixture", "stored record", TaskCreateOptions{})
	require.NoError(t, err)
	exploration := NewExplorationNodeStoreWithDB(pg)
	node, err := exploration.AddNode(task.ExplorationID, KindFinding, map[string]any{"severity": "low", "summary": "fixture"}, 0, "confirmed", "fixture", nil)
	require.NoError(t, err)
	id, err := NewFindingStoreWithDB(pg).AddFinding(task.ID, node, "fixture", "name", "low", "summary", "evidence", "fixture", nil)
	require.NoError(t, err)
	store := NewFindingStoreWithDB(pg)
	before, found, _, err := store.SetFindingStatusWithNotify(t.Context(), id, "confirmed")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "pending", before)
	n, err := store.SetFindingSeverity(id, "high")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	n, err = store.SetFindingName(id, "edited")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	row, err := store.GetFinding(id)
	require.NoError(t, err)
	require.Equal(t, "confirmed", row.Status)
	require.Equal(t, "high", row.Severity)
	require.Equal(t, "edited", row.Name)
	origin, err := exploration.GetNode(task.ExplorationID, node)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(origin.Payload, &payload))
	require.Equal(t, "high", payload["severity"])
	require.Equal(t, "edited", payload["name"])
	rows, total, err := store.ListFindingsPage(FindingFilter{Status: "confirmed"}, 1, 20)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	n, err = store.DeleteFinding(id)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	row, err = store.GetFinding(id)
	require.NoError(t, err)
	require.Nil(t, row)
	origin, err = exploration.GetNode(task.ExplorationID, node)
	require.NoError(t, err)
	require.Nil(t, origin)
}

func TestFindingBunFiltersAndExport(t *testing.T) {
	pg, _ := initTestDB(t)
	// No legacy connection is available to the store or its asset-tree queries.
	d := &DB{Operator: pg.Operator}
	store := NewFindingStoreWithDB(d)
	rows, err := store.ListFindings(10)
	require.NoError(t, err)
	require.Nil(t, rows)
	empty, err := NewStatisticsStoreWithDB(d).FindingStats()
	require.NoError(t, err)
	require.Equal(t, []string{}, empty.VulnClasses)
	require.Equal(t, []FindingTaskOption{}, empty.Tasks)

	explorations := NewExplorationStoreWithDB(d)
	exp, err := explorations.Create("fixture", "fixture")
	require.NoError(t, err)
	asset, err := NewAssetStoreWithDB(d).UpsertRootDomain(UpsertRootDomainReq{Domain: "finding.invalid"})
	require.NoError(t, err)
	marker := "Owner's ?0 %_\\ 中文"
	result, err := explorations.RecordFinding(t.Context(), RecordFindingInput{
		ExplorationID: exp,
		VulnClass:     "fixture", Severity: SeverityHigh, AssetIDs: []int64{asset}, Summary: "summary",
	})
	require.NoError(t, err)
	_, err = store.SetFindingReportByNodeID(result.NodeID, marker)
	require.NoError(t, err)
	// This row would also match if percent and underscore were treated as wildcards.
	_, err = store.AddFinding(0, 0, "fixture", "Owner's ?0 XYZ\\ 中文", SeverityHigh, "", "", "", []int64{asset})
	require.NoError(t, err)
	detached, err := store.AddFinding(0, 0, "other", marker, SeverityLow, "", "", "", nil)
	require.NoError(t, err)
	filter := FindingFilter{Query: marker, Severity: SeverityHigh, Status: FindingPending,
		VulnClass: "fixture", TaskID: FindingUnassignedTask, AssetScope: assetKey(asset), Sort: "severity"}
	rows, total, err := store.ListFindingsPage(filter, 1, 5)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	require.Equal(t, result.FindingID, rows[0].ID)
	require.Equal(t, "fixture", rows[0].VulnClass)
	require.Equal(t, []int64{asset}, rows[0].AssetIDs)
	require.Empty(t, rows[0].Report)
	groups, count, total, err := store.ListFindingGroups(filter, 1, 5)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.Equal(t, 1, total)
	require.Len(t, groups, 1)
	require.Nil(t, groups[0].TaskID)
	require.Equal(t, 1, groups[0].High)
	tree, err := store.BuildFindingAssetTree(filter)
	require.NoError(t, err)
	require.Equal(t, 1, tree.FindingTotal)
	export, err := store.ListFindingsForExport(filter, nil)
	require.NoError(t, err)
	require.Len(t, export, 1)
	require.Equal(t, marker, export[0].Report)
	export, err = store.ListFindingsForExport(filter, []int64{detached, detached})
	require.NoError(t, err)
	require.Len(t, export, 1)
	require.Equal(t, detached, export[0].ID)
	require.Nil(t, export[0].TaskID)
	require.Nil(t, export[0].NodeID)
	require.Equal(t, []int64{}, export[0].AssetIDs)
	_, err = store.SetFindingName(detached, "bad\x00name")
	require.Error(t, err)
	_, _, _, err = store.ListFindingGroups(FindingFilter{Query: "bad\x00query"}, 1, 2)
	require.Error(t, err)
}

func TestFindingBunEvidenceBorrowsCallerTransaction(t *testing.T) {
	pg, _ := initTestDB(t)
	ctx := t.Context()
	task, err := NewTaskStoreWithDB(pg).CreateTaskWithOptions("transaction", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	nodeStore := NewExplorationNodeStoreWithDB(pg)
	intent, err := nodeStore.AddIntent(task.ExplorationID, nil, 1, nil, "")
	require.NoError(t, err)
	in := RecordFindingInput{TaskID: task.ID, ExplorationID: task.ExplorationID, IntentID: intent,
		Name: "owner's ?0", VulnClass: "fixture", Summary: "fixture", Severity: SeverityMedium}
	snapshot := TrafficEvidenceSnapshot{SourceTrafficID: "fixture", Method: "GET", URL: "https://fixture.invalid/",
		Status: 200, ReqHash: strings.Repeat("a", 64), RespHash: strings.Repeat("b", 64)}
	snapshot.ID = TrafficSnapshotID(snapshot)
	prepared := []PreparedTrafficEvidence{{Snapshot: snapshot, Ref: TrafficRef{Role: "proof", Note: in.Name}}}
	aborted := errors.New("caller rollback")
	for _, legacy := range []bool{false, true} {
		var recorded *RecordedFinding
		err = pg.RunInTx(ctx, func(ctx context.Context, op Operator) error {
			borrowed := &DB{Operator: op}
			if legacy {
				store := &evidenceStore{db: borrowed}
				err := store.withSQLTx(ctx, func(tx *sql.Tx) error {
					var err error
					recorded, err = RecordFindingTx(ctx, tx, in, prepared)
					if err != nil {
						return err
					}
					require.NoError(t, LockFindingEvidenceTx(tx, recorded.FindingID, &recorded.Traffic.Version))
					require.NoError(t, AddFindingTrafficTx(tx, recorded.FindingID, prepared))
					traffic, err := FindingTrafficTx(tx, recorded.FindingID)
					require.NoError(t, err)
					require.Equal(t, recorded.Traffic, traffic)
					return nil
				})
				require.NoError(t, err)
			} else {
				var err error
				recorded, err = NewEvidenceStoreWithDB(borrowed).Record(ctx, in, func() ([]PreparedTrafficEvidence, error) { return prepared, nil })
				require.NoError(t, err)
			}
			require.Len(t, recorded.Traffic.Bindings, 1)
			binding := recorded.Traffic.Bindings[0]
			require.Equal(t, snapshot.ID, binding.Snapshot.ID)
			require.Equal(t, in.Name, binding.Note)
			require.EqualValues(t, 1, recorded.Traffic.Version)
			store := NewFindingStoreWithDB(borrowed)
			_, err := store.SetFindingReportVersionByNodeID(ctx, recorded.NodeID, "report", &recorded.Traffic.Version)
			require.NoError(t, err)
			_, found, notified, err := store.SetFindingStatusWithNotify(ctx, recorded.FindingID, FindingConfirmed)
			require.NoError(t, err)
			require.True(t, found)
			require.True(t, notified)
			row, err := store.GetFinding(recorded.FindingID)
			require.NoError(t, err)
			require.NotNil(t, row)
			require.Equal(t, 1, row.TrafficCount)
			require.Equal(t, "report", row.Report)
			require.Equal(t, recorded.Traffic.Version, row.ReportEvidenceVersion)
			events, err := op.Core.NewSelect().Table("notification_events").Where("finding_id = ?", row.ID).Count(ctx)
			require.NoError(t, err)
			require.Equal(t, 2, events)
			return aborted
		})
		require.ErrorIs(t, err, aborted)
		row, err := NewFindingStoreWithDB(pg).GetFinding(recorded.FindingID)
		require.NoError(t, err)
		require.Nil(t, row)
		node, err := nodeStore.GetNode(task.ExplorationID, recorded.NodeID)
		require.NoError(t, err)
		require.Nil(t, node)
		for _, table := range []string{"notification_events", "traffic_evidence_snapshots", "finding_traffic_bindings"} {
			n, err := pg.Core.NewSelect().Table(table).Count(ctx)
			require.NoError(t, err)
			require.Zero(t, n, table)
		}
	}
}

func TestFindingEvidenceLockNamespace(t *testing.T) {
	for _, reserved := range []int64{7337741001, 7337741002, 7337741003} {
		if findingEvidenceLockKey == reserved {
			t.Fatal("evidence lock collides with migration/test/company lock")
		}
	}
}
