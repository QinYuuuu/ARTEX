package db

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTokenStatsBySessionUsesCompleteIntentHistory(t *testing.T) {
	d, _ := initTestDB(t)

	expID, err := NewExplorationStoreWithDB(d).Create("token sessions", "aggregate complete session history")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	store := NewExplorationActivityStoreWithDB(d)

	nodeStore := NewExplorationNodeStoreWithDB(d)
	intentID, err := nodeStore.AddIntent(expID, map[string]any{"summary": "worker session"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	factID, err := nodeStore.AddNode(expID, KindFact, map[string]any{"summary": "not a worker"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}

	otherExpID, err := NewExplorationStoreWithDB(d).Create("other token sessions", "foreign intent must not match")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, otherExpID)
	foreignIntentID, err := nodeStore.AddIntent(otherExpID, map[string]any{"summary": "foreign worker"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}

	appendResult := func(nodeID *int64, worker string, input, output, read, write int) {
		t.Helper()
		if _, appendErr := store.AppendActivity(expID, Activity{
			NodeID:           nodeID,
			Worker:           worker,
			Kind:             "result",
			InputTokens:      &input,
			OutputTokens:     &output,
			CacheReadTokens:  &read,
			CacheWriteTokens: &write,
		}); appendErr != nil {
			t.Fatal(appendErr)
		}
	}

	appendResult(nil, "mainagent", 11, 12, 13, 14)
	appendResult(nil, "planner", 21, 22, 23, 24)
	// More than ActivityPage's default limit proves this aggregate reads the
	// persisted history directly instead of summing the currently loaded page.
	const completedRuns = 205
	for i := 0; i < completedRuns; i++ {
		appendResult(&intentID, fmt.Sprintf("work#%d", i%3+1), 1, 2, 3, 4)
	}

	// All three rows remain part of the legacy worker/whole-task totals, but none
	// represents a local Worker session and therefore none may create intent:*.
	appendResult(&factID, "work#fact", 31, 32, 33, 34)
	appendResult(nil, "work#missing-node", 41, 42, 43, 44)
	appendResult(&foreignIntentID, "work#foreign", 51, 52, 53, 54)
	ignoredInput := 1000
	if _, err := store.AppendActivity(expID, Activity{
		NodeID:      &intentID,
		Worker:      "work#1",
		Kind:        "usage",
		InputTokens: &ignoredInput,
	}); err != nil {
		t.Fatal(err)
	}

	sessions, err := store.TokenStatsBySession(expID)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]SessionTokenUsage, len(sessions))
	for _, usage := range sessions {
		got[usage.Session] = usage
	}
	if len(got) != 3 {
		t.Fatalf("sessions = %+v, want only main, plan, and the local intent", sessions)
	}
	assertSessionTokens(t, got["main:0"], "main:0", 11, 12, 13, 14)
	assertSessionTokens(t, got["plan"], "plan", 21, 22, 23, 24)
	assertSessionTokens(t, got[fmt.Sprintf("intent:%d", intentID)], fmt.Sprintf("intent:%d", intentID),
		completedRuns, completedRuns*2, completedRuns*3, completedRuns*4)

	workers, err := store.TokenStatsByWorker(expID)
	if err != nil {
		t.Fatal(err)
	}
	if len(workers) != 8 { // main, planner, 3 executors, and the 3 deliberately invalid session rows
		t.Fatalf("legacy workers changed: got %d entries: %+v", len(workers), workers)
	}
	total, err := store.TokenTotal(expID)
	if err != nil {
		t.Fatal(err)
	}
	assertTokenUsage(t, total,
		11+21+completedRuns+31+41+51,
		12+22+completedRuns*2+32+42+52,
		13+23+completedRuns*3+33+43+53,
		14+24+completedRuns*4+34+44+54)
}

func assertSessionTokens(t *testing.T, got SessionTokenUsage, session string, input, output, read, write int) {
	t.Helper()
	if got.Session != session || got.InputTokens != input || got.OutputTokens != output ||
		got.CacheReadTokens != read || got.CacheWriteTokens != write {
		t.Fatalf("session %q = %+v, want input=%d output=%d cache-read=%d cache-write=%d",
			session, got, input, output, read, write)
	}
}

func assertTokenUsage(t *testing.T, got TokenUsage, input, output, read, write int) {
	t.Helper()
	if got.InputTokens != input || got.OutputTokens != output ||
		got.CacheReadTokens != read || got.CacheWriteTokens != write {
		t.Fatalf("token total = %+v, want input=%d output=%d cache-read=%d cache-write=%d",
			got, input, output, read, write)
	}
}

// TestActivityHistoryPaginationBySession covers the reverse-paginated, per-session
// history added for the SSE remediation: Main/Plan/Worker filtering, before-cursor
// paging without gaps/overlap, hasMore, and the task-level snapshot cursor.
func TestActivityHistoryPaginationBySession(t *testing.T) {
	d, _ := initTestDB(t)

	expID, err := NewExplorationStoreWithDB(d).Create("test", "分页历史")
	if err != nil {
		t.Fatal(err)
	}
	defer d.BunDB.DB.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := NewExplorationActivityStoreWithDB(d)

	nodeStore := NewExplorationNodeStoreWithDB(d)
	intentA, err := nodeStore.AddIntent(expID, map[string]any{"summary": "intent A"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	intentB, err := nodeStore.AddIntent(expID, map[string]any{"summary": "intent B"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}

	// Interleave a mix of agents so a session filter must actually discriminate.
	// 25 main, 25 planner (Goal+Planner share worker=planner), 30 workerA, 5 workerB.
	appendN := func(n int, a Activity) {
		for range n {
			if _, err := es.AppendActivity(expID, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Interleaving order matters: emit round-robin-ish so ids of one session are
	// scattered, proving the WHERE filter (not a contiguous range) is what selects.
	for range 25 {
		appendN(1, Activity{Worker: "mainagent", Kind: "text", Summary: "m"})
		appendN(1, Activity{Worker: "planner", Kind: "text", Summary: "p"})
		appendN(1, Activity{NodeID: &intentA, Worker: "work#1", Kind: "text", Summary: "a"})
	}
	appendN(5, Activity{NodeID: &intentA, Worker: "work#1", Kind: "text", Summary: "a2"}) // workerA → 30 total
	appendN(5, Activity{NodeID: &intentB, Worker: "work#2", Kind: "text", Summary: "b"})

	// snapshot cursor = max id across the whole task.
	snap, err := es.ActivityMaxID(expID)
	if err != nil {
		t.Fatal(err)
	}

	// Helper: page through a whole session backward and assert coverage.
	collect := func(f ActivitySessionFilter, pageSize int) []Activity {
		var all []Activity
		before := int64(0)
		seen := map[int64]bool{}
		for {
			items, hasMore, err := es.ActivityPage(expID, f, before, pageSize)
			if err != nil {
				t.Fatal(err)
			}
			// ascending order within a page
			for i := 1; i < len(items); i++ {
				if items[i-1].ID >= items[i].ID {
					t.Fatalf("page not ascending: %d >= %d", items[i-1].ID, items[i].ID)
				}
			}
			// no overlap across pages
			for _, a := range items {
				if seen[a.ID] {
					t.Fatalf("duplicate id %d across pages", a.ID)
				}
				seen[a.ID] = true
			}
			all = append([]Activity{}, append(items, all...)...) // prepend older page
			if !hasMore || len(items) == 0 {
				break
			}
			before = items[0].ID
		}
		return all
	}

	main := collect(ActivitySessionFilter{Worker: "mainagent"}, 10)
	if len(main) != 25 {
		t.Fatalf("main count = %d, want 25", len(main))
	}
	plan := collect(ActivitySessionFilter{Worker: "planner"}, 7)
	if len(plan) != 25 {
		t.Fatalf("plan count = %d, want 25", len(plan))
	}
	wa := collect(ActivitySessionFilter{NodeID: &intentA}, 8)
	if len(wa) != 30 {
		t.Fatalf("workerA count = %d, want 30", len(wa))
	}
	wb := collect(ActivitySessionFilter{NodeID: &intentB}, 8)
	if len(wb) != 5 {
		t.Fatalf("workerB count = %d, want 5", len(wb))
	}
	// full ascending order across the reconstructed session
	for i := 1; i < len(wa); i++ {
		if wa[i-1].ID >= wa[i].ID {
			t.Fatalf("reconstructed session not ascending at %d", i)
		}
	}
	// latest page (before=0) must include the session's newest record.
	latest, hasMore, err := es.ActivityPage(expID, ActivitySessionFilter{NodeID: &intentA}, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !hasMore {
		t.Fatalf("workerA should have more than one page")
	}
	if latest[len(latest)-1].ID != wa[len(wa)-1].ID {
		t.Fatalf("latest page missing newest record")
	}
	// snapshot cursor is the whole-task max, ≥ any session's max.
	if snap < wa[len(wa)-1].ID {
		t.Fatalf("snapshot %d < workerA max %d", snap, wa[len(wa)-1].ID)
	}
}

func TestExplorationBunActivityProjectionsAndRollback(t *testing.T) {
	d, expID := bunExploration(t)
	activityStore := NewExplorationActivityStoreWithDB(d)
	nodeStore := NewExplorationNodeStoreWithDB(d)
	intent, err := nodeStore.AddIntent(expID, nil, 1, nil, "")
	require.NoError(t, err)
	tokenCount := 7
	input := Activity{NodeID: &intent, Worker: "worker's ?0", Kind: "result", ToolUseID: "call", IsError: true,
		Summary: "a\x00b\xff", Detail: "detail's ?0", Metadata: json.RawMessage(`{"x":"?0"}`), InputTokens: &tokenCount}
	id, err := activityStore.AppendActivity(expID, input)
	require.NoError(t, err)
	require.NoError(t, nodeStore.SetIntentState(expID, intent, "done"))
	// Discard deletes activity first, then observes that the intent is no longer open.
	require.Error(t, nodeStore.DiscardOpenIntent(expID, intent))
	rows, cursor, err := activityStore.ActivityList(expID, &intent, 0, 10)
	require.NoError(t, err)
	require.Equal(t, id, cursor)
	require.Len(t, rows, 1)
	require.Equal(t, "ab�", rows[0].Summary)
	require.Equal(t, input.ToolUseID, rows[0].ToolUseID)
	require.True(t, rows[0].IsError)
	require.Empty(t, rows[0].Detail)
	require.JSONEq(t, string(input.Metadata), string(rows[0].Metadata))
	require.Nil(t, rows[0].OutputTokens)
	require.Equal(t, &tokenCount, rows[0].InputTokens)
	inherited, more, err := activityStore.ActivityPageForTerminalIntent(expID, intent, 0, 10)
	require.NoError(t, err)
	require.False(t, more)
	rows[0].Metadata = nil
	require.Equal(t, rows, inherited)
	trace, err := activityStore.ActivityTraceSearch(expID, nil, "detail's ?0", 0)
	require.NoError(t, err)
	require.Len(t, trace, 1)
	require.Empty(t, trace[0].Detail)
	require.Nil(t, trace[0].InputTokens)
	details, err := activityStore.ActivityByIDs(expID, []int64{id, id})
	require.NoError(t, err)
	require.Len(t, details, 1)
	require.Equal(t, input.Detail, details[0].Detail)
	empty, err := activityStore.ActivityByIDs(expID, []int64{-1})
	require.NoError(t, err)
	require.Equal(t, []Activity{}, empty)
	totals, err := activityStore.TokenTotalsAll()
	require.NoError(t, err)
	require.Equal(t, TokenUsage{InputTokens: tokenCount}, totals[expID])
	last, err := NewActivityStoreWithDB(d).LastActivityAll()
	require.NoError(t, err)
	require.Positive(t, last[expID])
	cleanup, err := nodeStore.CancelIntent(expID, intent)
	require.NoError(t, err)
	require.Equal(t, int64(1), cleanup.Activities)
	after, err := activityStore.TokenTotal(expID)
	require.NoError(t, err)
	require.Equal(t, totals[expID], after)
}

func TestCommandHistoryFiltersAndTotals(t *testing.T) {
	d, id := bunExploration(t)
	other, err := NewExplorationStoreWithDB(d).Create("other", "")
	require.NoError(t, err)
	appendStep := func(expID int64, step Activity) int64 {
		t.Helper()
		stepID, err := NewExplorationActivityStoreWithDB(d).AppendActivity(expID, step)
		require.NoError(t, err)
		return stepID
	}
	const input = "Owner's ?0"
	first := appendStep(id, Activity{Kind: "tool_use", Worker: "reader", Tool: "List", ToolUseID: "first", Detail: input})
	appendStep(id, Activity{Kind: "tool_result", ToolUseID: "first", Detail: "failure", IsError: true})
	second := appendStep(id, Activity{Kind: "tool_use", Tool: "List", ToolUseID: "second"})
	appendStep(id, Activity{Kind: "tool_use", Tool: "Read", ToolUseID: "third", Detail: "list"})
	appendStep(id, Activity{Kind: "tool_use"})
	appendStep(other, Activity{Kind: "tool_use", Tool: "Other", Detail: "list"})
	appendStep(other, Activity{Kind: "text", Detail: "list"})

	store := NewActivityStoreWithDB(d)
	rows, total, err := store.ListCommands(&id, "LiSt", 1, 1)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, rows, 1)
	require.Equal(t, second, rows[0].ID)
	require.Empty(t, rows[0].Output)
	require.False(t, rows[0].IsError)
	stats, err := store.ToolStats(&id, "LiSt")
	require.NoError(t, err)
	require.Equal(t, []ToolStat{{Tool: "List", Total: 2, Errors: 1}, {Tool: "Read", Total: 1}}, stats)

	rows, total, err = store.ListCommands(&id, "owner's ?0", -1, 0)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, rows, 1)
	require.False(t, rows[0].CreatedAt.IsZero())
	require.Equal(t, CommandRecord{ID: first, ExpID: id, Worker: "reader", Tool: "List", Command: input, Output: "failure", IsError: true, CreatedAt: rows[0].CreatedAt}, rows[0])
	rows, total, err = store.ListCommands(nil, "list", 0, 50)
	require.NoError(t, err)
	require.Equal(t, 4, total)
	require.Len(t, rows, 4)
	require.Equal(t, other, rows[0].ExpID)
	stats, err = store.ToolStats(&id, "")
	require.NoError(t, err)
	require.Contains(t, stats, ToolStat{Tool: "-", Total: 1})
	stats, err = store.ToolStats(&id, "failure")
	require.NoError(t, err)
	require.Equal(t, []ToolStat{}, stats, "output is not part of the search")
	rows, total, err = store.ListCommands(&id, "", 1<<30, 4)
	require.NoError(t, err)
	require.Equal(t, 4, total)
	require.Equal(t, []CommandRecord{}, rows)
	_, _, err = store.ListCommands(nil, "\x00", 0, 10)
	require.Error(t, err)
}
