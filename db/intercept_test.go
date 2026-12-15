package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestInterceptApprovalFilters(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	store := NewInterceptStoreWithDB(d)
	scope := "approval-filter-" + t.Name()
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE task_id IN ($1,$2)`, scope, scope+"-other") })
	rule, err := store.CreateInterceptRule("filter fixture", "tool_name", "string", "Bash", "deny", "fixture", 1, true, false, 0, "deny")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_rules WHERE id=$1`, rule.ID) })
	filter := InterceptApprovalFilter{Status: "denied", DecisionSource: "model"}
	_, baseline, err := store.ListAllInterceptsPage(1, 20, filter)
	if err != nil {
		t.Fatal(err)
	}
	expected := []int64{}
	for _, task := range []string{scope, scope + "-other"} {
		copies := 3
		if task != scope {
			copies = 1
		}
		for _, status := range []string{"pending", "allowed", "denied", "timeout"} {
			for _, source := range []string{"model", "rule", "unknown"} {
				for i := 0; i < copies; i++ {
					var ruleID int64
					reason := "legacy reason"
					if source == "rule" {
						ruleID = rule.ID
					}
					if source == "model" {
						reason = "[模型] fixture"
					}
					id, err := store.CreateDecidedIntercept(ruleID, 0, task, "test", "Bash", []byte(`{"command":"fixture"}`), status, reason)
					if err != nil {
						t.Fatal(err)
					}
					// Legacy source fields and tied timestamps must filter/page consistently.
					if i == 0 {
						if _, err = d.Exec(`UPDATE intercept_pending SET decision_source='' WHERE id=$1`, id); err != nil {
							t.Fatal(err)
						}
					}
					if task == scope && status == "denied" && source == "model" {
						expected = append(expected, id)
					}
				}
			}
		}
	}
	if _, err := d.Exec(`UPDATE intercept_pending SET created_at='2099-01-01' WHERE task_id IN ($1,$2)`, scope, scope+"-other"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		filter InterceptApprovalFilter
		want   int
	}{
		{"all", InterceptApprovalFilter{}, 36},
	}
	for _, s := range []string{"pending", "allowed", "denied", "timeout"} {
		cases = append(cases, struct {
			name   string
			filter InterceptApprovalFilter
			want   int
		}{s, InterceptApprovalFilter{Status: s}, 9})
	}
	for _, s := range []string{"model", "rule", "unknown"} {
		cases = append(cases, struct {
			name   string
			filter InterceptApprovalFilter
			want   int
		}{s, InterceptApprovalFilter{DecisionSource: s}, 12})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, total, err := store.ListTaskInterceptsPage(scope, 1, 100, tc.filter)
			if err != nil || total != tc.want || len(rows) != tc.want {
				t.Fatalf("count=%d rows=%d err=%v", total, len(rows), err)
			}
			for _, r := range rows {
				if r.TaskID == nil || *r.TaskID != scope || tc.filter.Status != "" && r.Status != tc.filter.Status || tc.filter.DecisionSource != "" && r.DecisionSource != tc.filter.DecisionSource {
					t.Fatalf("nonmatching row: %+v", r)
				}
			}
		})
	}
	slices.Reverse(expected)
	var seen []int64
	for page := 1; page <= 2; page++ {
		rows, total, err := store.ListTaskInterceptsPage(scope, page, 2, filter)
		if err != nil || total != 3 {
			t.Fatalf("page %d total=%d err=%v", page, total, err)
		}
		for _, r := range rows {
			seen = append(seen, r.ID)
		}
	}
	if !slices.Equal(seen, expected) {
		t.Fatalf("unstable combined-filter pagination: got %v want %v", seen, expected)
	}
	rows, total, err := store.ListTaskInterceptsPage(scope, 3, 2, filter)
	if err != nil || len(rows) != 0 || total != 3 {
		t.Fatalf("empty page count=%d rows=%d err=%v", total, len(rows), err)
	}
	_, total, err = store.ListAllInterceptsPage(1, 100, filter)
	if err != nil || total != baseline+4 {
		t.Fatalf("global filter count=%d want=%d err=%v", total, baseline+4, err)
	}
	// Values must remain SQL parameters even for direct store callers.
	rows, total, err = store.ListTaskInterceptsPage(scope, 1, 20, InterceptApprovalFilter{Status: "denied' OR 1=1 --"})
	if err != nil || total != 0 || len(rows) != 0 {
		t.Fatalf("invalid value escaped filter: %d %v", total, err)
	}
	// A rule's persisted source survives deletion of its associated rule.
	_, err = d.Exec(`UPDATE intercept_pending SET decision_source='rule' WHERE task_id=$1 AND rule_id=$2`, scope, rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.DeleteInterceptRule(rule.ID); err != nil {
		t.Fatal(err)
	}
	rows, total, err = store.ListTaskInterceptsPage(scope, 1, 100, InterceptApprovalFilter{DecisionSource: "rule"})
	if err != nil || total != 12 {
		t.Fatalf("deleted-rule source count=%d err=%v", total, err)
	}
	for _, r := range rows {
		if r.RuleID != nil || r.DecisionSource != "rule" {
			t.Fatal("deleted rule lost its source")
		}
	}
}

func TestInterceptDetails(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	store := NewInterceptStoreWithDB(d)
	create := func(t *testing.T, audit *InterceptAudit) int64 {
		t.Helper()
		id, err := store.CreateInterceptPending(0, 0, "approval-detail-test", "test", "Write", []byte(`{"path":"report.md"}`), "[模型] 请确认", audit)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE id=$1`, id) })
		return id
	}
	t.Run("legacy and lazy payload", func(t *testing.T) {
		id := create(t, nil)
		got, err := store.GetInterceptDetail(id)
		if err != nil || got == nil || got.Audit != nil {
			t.Fatalf("legacy: %+v %v", got, err)
		}
		create(t, &InterceptAudit{UserMessage: "snapshot-only-marker", InitialAction: "ask"})
		items, err := store.ListTaskIntercepts("approval-detail-test")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(items)
		if strings.Contains(string(raw), "snapshot-only-marker") || strings.Contains(string(raw), `"audit"`) {
			t.Fatal("snapshot leaked into list response")
		}
		missing, err := store.GetInterceptDetail(-1)
		if err != nil || missing != nil {
			t.Fatal("missing record not reported")
		}
	})
	t.Run("decision race and exact output", func(t *testing.T) {
		id := create(t, &InterceptAudit{RunID: "run", ToolUseID: "call", Correlation: "exact", InitialAction: "ask", ExecutionStatus: "not_started"})
		var wins atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				ok, err := store.ResolveIntercept(id, "allowed", "allow", "人工允许执行")
				if err != nil {
					t.Error(err)
				}
				if ok {
					wins.Add(1)
				}
			})
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("%d decisions won", wins.Load())
		}
		ok, err := store.ResolveIntercept(id, "timeout", "deny", "late timeout")
		if err != nil || ok {
			t.Fatal("timeout overwrote decision")
		}
		if err := store.CompleteIntercept(id, "different-run", "call", "succeeded", "WRONG", false); err != nil {
			t.Fatal(err)
		}
		got, _ := store.GetInterceptDetail(id)
		if got.Audit.Output != "" {
			t.Fatal("cross-run result attached")
		}
		if err := store.CompleteIntercept(id, "run", "call", "failed", "permission denied", true); err != nil {
			t.Fatal(err)
		}
		got, err = store.GetInterceptDetail(id)
		if err != nil || got.Status != "allowed" || got.Audit.InitialAction != "ask" || got.Audit.ExecutionStatus != "failed" || !got.Audit.OutputTruncated {
			t.Fatalf("wrong details: %+v %v", got, err)
		}
		if err := store.CompleteIntercept(id, "run", "call", "succeeded", "late duplicate", false); err != nil {
			t.Fatal(err)
		}
		got, _ = store.GetInterceptDetail(id)
		if got.Audit.Output != "permission denied" {
			t.Fatal("duplicate result rewrote output")
		}
	})
	t.Run("denied output and timeout allow", func(t *testing.T) {
		id := create(t, &InterceptAudit{RunID: "run", ToolUseID: "call", ExecutionStatus: "not_started"})
		if _, err := store.ResolveIntercept(id, "denied", "deny", "人工拒绝"); err != nil {
			t.Fatal(err)
		}
		if err := store.CompleteIntercept(id, "run", "call", "failed", "Blocked by hook", false); err != nil {
			t.Fatal(err)
		}
		got, _ := store.GetInterceptDetail(id)
		if got.Audit.ExecutionStatus != "not_executed" || got.Audit.Output != "" {
			t.Fatal("denial presented as executed")
		}
		id = create(t, &InterceptAudit{RunID: "run2", ToolUseID: "call2", Correlation: "exact", InitialAction: "ask"})
		if _, err := store.ResolveIntercept(id, "timeout", "allow", "超时允许"); err != nil {
			t.Fatal(err)
		}
		if err := store.CompleteIntercept(id, "run2", "call2", "succeeded", "ok", false); err != nil {
			t.Fatal(err)
		}
		got, _ = store.GetInterceptDetail(id)
		if got.Status != "timeout" || got.Audit.EffectiveAction != "allow" || got.Audit.ExecutionStatus != "succeeded" {
			t.Fatal("timeout action lost")
		}
	})
	t.Run("archive compatibility", func(t *testing.T) {
		for _, legacy := range []bool{true, false} {
			id := create(t, &InterceptAudit{InitialAction: "ask", ExecutionStatus: "not_started"})
			var raw []byte
			if err := d.QueryRow(`SELECT row_to_json(ip) FROM intercept_pending ip WHERE id=$1`, id).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var row map[string]any
			if err := json.Unmarshal(raw, &row); err != nil {
				t.Fatal(err)
			}
			if legacy {
				delete(row, "audit")
				delete(row, "decision_source")
			}
			archived, _ := json.Marshal([]map[string]any{row})
			tx, err := d.Core.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`DELETE FROM intercept_pending WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
			var archiveRows []dto.TaskArchiveInterceptPending
			if err := json.Unmarshal(archived, &archiveRows); err != nil {
				t.Fatal(err)
			}
			if err := restoreInterceptRows(t.Context(), tx, archiveRows); err != nil {
				t.Fatalf("legacy=%t: %v", legacy, err)
			}
			var status, source string
			var auditJSON []byte
			if err := tx.QueryRow(`SELECT status, decision_source, audit FROM intercept_pending WHERE id=?`, id).Scan(&status, &source, &auditJSON); err != nil {
				t.Fatal(err)
			}
			if status != "timeout" || source != "model" {
				t.Fatalf("restored %s/%s", status, source)
			}
			if legacy && len(auditJSON) > 0 {
				t.Fatal("fabricated legacy audit")
			}
			if !legacy {
				var a InterceptAudit
				if err := json.Unmarshal(auditJSON, &a); err != nil {
					t.Fatal(err)
				}
				if a.InitialAction != "ask" || a.EffectiveAction != "deny" || a.ExecutionStatus != "not_executed" {
					t.Fatalf("restored audit: %+v", a)
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestInterceptExecutionNavigation(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	store := NewInterceptStoreWithDB(d)
	approval := func(conv int64, task, id string, exact bool) int64 {
		t.Helper()
		audit := &InterceptAudit{ToolUseID: id, Correlation: "exact"}
		if !exact {
			audit.Correlation = "ambiguous"
		}
		n, err := store.CreateInterceptPending(0, conv, task, "display-name-is-not-a-session-id", "Bash", []byte(`{"command":"pwd"}`), "review", audit)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE id=$1`, n) })
		return n
	}
	conversations := &conversationStore{db: d}
	conv := func() int64 {
		t.Helper()
		c, err := conversations.CreateConversation("test", "navigation", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM conversations WHERE id=$1`, c.ID) })
		return c.ID
	}
	addConv := func(c int64, kind, id string) int64 {
		t.Helper()
		seq, err := conversations.AppendConvActivity(c, Activity{Worker: "test", Kind: kind, Tool: "Bash", ToolUseID: id, Summary: "pwd"})
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	t.Run("conversation scope and old paginated call", func(t *testing.T) {
		c1, c2 := conv(), conv()
		seq := addConv(c1, "tool_use", "same-id")
		addConv(c1, "tool_result", "same-id")
		addConv(c2, "tool_use", "same-id")
		addConv(c2, "tool_result", "same-id")
		for range 210 {
			addConv(c1, "text", "")
		}
		id := approval(c1, "", "same-id", true)
		got, err := store.GetInterceptExecution(id)
		if err != nil || got.Seq != seq || len(got.Items) != 2 || *got.ConversationID != c1 {
			t.Fatalf("wrong conversation target: %+v %v", got, err)
		}
		addConv(c1, "tool_use", "same-id")
		if _, err := store.GetInterceptExecution(id); !errors.Is(err, ErrInterceptExecutionUnavailable) {
			t.Fatal("duplicate call ID selected an arbitrary execution")
		}
	})
	t.Run("task sessions and result pairing", func(t *testing.T) {
		task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("navigation", "fixture", TaskCreateOptions{PlanHeartbeatSeconds: 600})
		if err != nil {
			t.Fatal(err)
		}
		exp := task.ExplorationID
		t.Cleanup(func() {
			_, _ = d.Exec(`DELETE FROM tasks WHERE id=$1`, task.ID)
			_, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, exp)
		})
		es := NewExplorationActivityStoreWithDB(d)
		intent, err := NewExplorationNodeStoreWithDB(d).AddIntent(exp, map[string]any{"summary": "do not parse agent label"}, 1, nil, "planner")
		if err != nil {
			t.Fatal(err)
		}
		seg := 3
		for _, tc := range []struct {
			worker, key string
			node        *int64
			segment     *int
		}{{"work#7", fmt.Sprintf("intent:%d", intent), &intent, nil}, {"planner", "plan", nil, nil}, {"mainagent", "main:3", nil, &seg}, {"mainagent", "main:0", nil, nil}} {
			callID := "call-" + tc.key
			a := Activity{Worker: tc.worker, NodeID: tc.node, MainSeg: tc.segment, Kind: "tool_use", Tool: "Bash", ToolUseID: callID, Summary: "pwd"}
			seq, err := es.AppendActivity(exp, a)
			if err != nil {
				t.Fatal(err)
			}
			a.Kind = "tool_result"
			if _, err := es.AppendActivity(exp, a); err != nil {
				t.Fatal(err)
			}
			got, err := store.GetInterceptExecution(approval(0, fmt.Sprint(task.ID), callID, true))
			if err != nil || got.Seq != seq || got.Session != tc.key || len(got.Items) != 2 {
				t.Fatalf("wrong task session: %+v %v", got, err)
			}
		}
		deletedCall := "deleted-session-call"
		deletedSeq, err := es.AppendActivity(exp, Activity{Worker: "work#9", NodeID: &intent, Kind: "tool_use", Tool: "Bash", ToolUseID: deletedCall})
		if err != nil {
			t.Fatal(err)
		}
		deletedApproval := approval(0, fmt.Sprint(task.ID), deletedCall, true)
		if _, err = d.Exec(`DELETE FROM activity WHERE id=$1`, deletedSeq); err != nil {
			t.Fatal(err)
		}
		if _, err = store.GetInterceptExecution(deletedApproval); !errors.Is(err, ErrInterceptSessionDeleted) {
			t.Fatalf("deleted session: %v", err)
		}
		if _, err = d.Exec(`UPDATE tasks SET archived_at=NOW() WHERE id=$1`, task.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = store.GetInterceptExecution(deletedApproval); !errors.Is(err, ErrInterceptTaskDeleted) {
			t.Fatalf("archived task: %v", err)
		}
		if _, err = d.Exec(`UPDATE tasks SET archived_at=NULL WHERE id=$1`, task.ID); err != nil {
			t.Fatal(err)
		}
		a := Activity{Worker: "work#7", NodeID: &intent, Kind: "tool_use", Tool: "Bash", ToolUseID: "unpaired", Summary: "pwd"}
		if _, err := es.AppendActivity(exp, a); err != nil {
			t.Fatal(err)
		}
		id := approval(0, fmt.Sprint(task.ID), "unpaired", true)
		got, err := store.GetInterceptExecution(id)
		if err != nil || len(got.Items) != 1 {
			t.Fatal("pending call is not navigable")
		}
		a.Kind = "tool_result"
		a.Worker = "different-worker"
		if _, err := es.AppendActivity(exp, a); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetInterceptExecution(id); !errors.Is(err, ErrInterceptExecutionUnavailable) {
			t.Fatal("cross-worker result was paired")
		}
	})
	if _, err := store.GetInterceptExecution(approval(conv(), "", "missing", true)); !errors.Is(err, ErrInterceptSessionDeleted) {
		t.Fatalf("missing call: %v", err)
	}
	for _, id := range []int64{approval(conv(), "", "", true), approval(conv(), "", "duplicate", false)} {
		if _, err := store.GetInterceptExecution(id); !errors.Is(err, ErrInterceptExecutionUnavailable) {
			t.Fatalf("invented execution for %d", id)
		}
	}
	if got, err := store.GetInterceptExecution(-1); err != nil || got != nil {
		t.Fatal("missing approval")
	}
}

// 内置「删除类接口路径」规则匹配的是整个 tool_input JSON 串，因此用例直接以
// JSON 形态给出，与 Interceptor 实际拿到的 subject 一致。
func TestDeleteEndpointPathPattern(t *testing.T) {
	re := regexp.MustCompile(deleteEndpointPathPattern)

	hit := []string{
		`{"command":"curl -s 'http://t.com/api/user/delete?id=1'"}`,    // GET 打删除接口
		`{"command":"curl -X POST http://t.com/admin/delete -d id=1"}`, // POST 打删除接口
		`{"command":"curl 'http://t.com/api/deleteAll'"}`,
		`{"command":"curl 'http://t.com/api/delete_user?id=1'"}`,
		`{"command":"curl 'http://t.com/api/delete-user?id=1'"}`,
		`{"url":"http://t.com/api/remove?id=1"}`,
		`{"command":"curl http://t.com/files/unlink/3"}`,
		`{"command":"curl http://t.com/api/del?id=2"}`,
		`{"command":"curl -X POST http://t/v1/erase"}`,
		`{"command":"curl http://t/admin/destroyAll"}`, // v1 的路径规则不允许后缀，这里补上
	}
	for _, s := range hit {
		if !re.MatchString(s) {
			t.Errorf("应命中却放行: %s", s)
		}
	}

	// 动词后必须跟分隔符，避免 /delivery、/details 这类只读路径被误拦。
	miss := []string{
		`{"command":"curl 'http://t.com/api/delivery?id=1'"}`,
		`{"command":"curl 'http://t.com/order/details'"}`,
		`{"command":"curl 'http://t.com/api/delta/sync'"}`,
		`{"command":"curl 'http://t.com/user/delegate'"}`,
		`{"command":"curl 'http://delete.example.com/'"}`, // 删除动词出现在域名而非路径
		`{"command":"curl 'http://t.com/remote/status'"}`,
		`{"command":"nmap -p80 10.0.0.1"}`,
	}
	for _, s := range miss {
		if re.MatchString(s) {
			t.Errorf("误拦: %s", s)
		}
	}
}

func TestInterceptRuleAndPendingRoundTrip(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewInterceptStoreWithDB(d)
	rule, err := store.CreateInterceptRule("first", "tool_name", "string", "Read", "ask", "", 1, true, true, 60, "deny")
	require.NoError(t, err)
	updated, err := store.UpdateInterceptRule(rule.ID, "updated", "tool_input", "regex", "owner's ?0", "ask", "review", 0, false, false, 0, "allow")
	require.NoError(t, err)
	require.Equal(t, rule.ID, updated.ID)
	require.False(t, updated.Enabled)
	require.False(t, updated.TimeoutEnabled)
	require.Zero(t, updated.TimeoutSeconds)
	require.Equal(t, "owner's ?0", updated.Pattern)
	require.NoError(t, store.ToggleInterceptRule(rule.ID, true))
	rules, err := store.ListInterceptRules()
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(rules, func(r InterceptRule) bool { return r.ID == rule.ID && r.Enabled }))
	id, err := store.CreateInterceptPending(rule.ID, 0, "", "agent", "Read", nil, "review")
	require.NoError(t, err)
	pending, err := store.GetInterceptPending(id)
	require.NoError(t, err)
	require.Nil(t, pending.ConversationID)
	require.Nil(t, pending.TaskID)
	require.Nil(t, pending.DecidedAt)
	require.JSONEq(t, "{}", string(pending.ToolInput))
	rows, err := store.ListPendingIntercepts()
	require.NoError(t, err)
	require.Contains(t, rows, *pending)
	all, err := store.ListAllIntercepts(0)
	require.NoError(t, err)
	require.Nil(t, all)
	require.NoError(t, store.DeleteInterceptRule(rule.ID))
	_, err = store.UpdateInterceptRule(rule.ID, "deleted", "tool_name", "string", "Read", "ask", "", 1, true, true, 60, "deny")
	require.ErrorIs(t, err, sql.ErrNoRows)
}
