package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillStoreQueries(t *testing.T) {
	d, _ := initTestDB(t)
	ledger := NewUsageStoreWithDB(d)
	store := NewSkillStoreWithDB(d)
	require.NoError(t, ledger.InsertSkillUsage(&SkillUsage{Skill: "demo", AgentKey: "worker", TaskID: 42, SessionID: "session", ArgsLen: 12, Found: true}))
	require.NoError(t, ledger.InsertSkillUsage(&SkillUsage{Skill: "demo", Found: false}))
	require.NoError(t, ledger.InsertSkillUsage(&SkillUsage{Skill: "demo", Found: true}))
	calls, err := store.RecentSkillCalls(t.Context(), "demo", 0)
	require.NoError(t, err)
	require.Len(t, calls, 2)
	require.False(t, calls[0].TS.IsZero())
	require.Equal(t, "", calls[0].AgentKey)
	require.EqualValues(t, 0, calls[0].TaskID)
	require.Equal(t, "worker", calls[1].AgentKey)
	require.EqualValues(t, 42, calls[1].TaskID)
	require.Equal(t, "session", calls[1].SessionID)
	require.Equal(t, 12, calls[1].ArgsLen)
	limited, err := store.RecentSkillCalls(t.Context(), "demo", 1)
	require.NoError(t, err)
	require.Len(t, limited, 1)
	empty, err := store.RecentSkillCalls(t.Context(), "unknown", 0)
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = store.RecentSkillCalls(ctx, "demo", 1)
	require.Error(t, err)
	_, err = d.BunDB.DB.Exec(`INSERT INTO agent_skill_visibility(agent_id,skill_name,enabled) SELECT id,'demo',true FROM agents LIMIT 1`)
	require.NoError(t, err)
	_, err = d.BunDB.DB.Exec(`INSERT INTO agent_skill_visibility(agent_id,skill_name,enabled) SELECT id,'other',true FROM agents LIMIT 1`)
	require.NoError(t, err)
	require.NoError(t, store.DeleteSkillVisibility(t.Context(), "demo"))
	var count int
	require.NoError(t, d.BunDB.DB.QueryRow(`SELECT COUNT(*) FROM agent_skill_visibility WHERE skill_name='demo'`).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, d.BunDB.DB.QueryRow(`SELECT COUNT(*) FROM agent_skill_visibility WHERE skill_name='other'`).Scan(&count))
	require.Equal(t, 1, count)
}

// TestSkillUsageLedger writes a few rows and checks the three aggregates the
// skills page relies on: per-skill totals (resolved calls only), the miss list,
// and the recent-call list.
func TestSkillUsageLedger(t *testing.T) {
	pg, _ := initTestDB(t)
	d := &DB{Operator: pg.Operator}
	ledger := NewUsageStoreWithDB(d)
	const (
		skillA  = "zz-test-skill-a"
		missing = "zz-test-skill-missing"
	)
	rows := []*SkillUsage{
		{Skill: skillA, AgentKey: "worker", TaskID: 991, ExplorationID: 5, IntentID: 7, ArgsLen: 12, Found: true},
		{Skill: skillA, AgentKey: "worker", TaskID: 991, ExplorationID: 5, ArgsLen: 0, Found: true},
		{Skill: skillA, AgentKey: "planner", TaskID: 992, ExplorationID: 6, Found: true},
		{Skill: skillA, AgentKey: "chatbot", SessionID: "conv-1", Found: true},
		{Skill: missing, AgentKey: "worker", TaskID: 991, Found: false},
		{Skill: missing, AgentKey: "worker", TaskID: 991, Found: false},
	}
	for _, r := range rows {
		if err := ledger.InsertSkillUsage(r); err != nil {
			t.Fatalf("insert %s: %v", r.Skill, err)
		}
	}

	statistics := NewStatisticsStoreWithDB(d)
	stats, err := statistics.SkillStats()
	if err != nil {
		t.Fatal(err)
	}
	var got *SkillStat
	for i := range stats {
		if stats[i].Skill == skillA {
			got = &stats[i]
		}
		if stats[i].Skill == missing {
			t.Fatalf("misses must not appear in SkillStats: %+v", stats[i])
		}
	}
	if got == nil {
		t.Fatalf("skill %s absent from SkillStats", skillA)
	}
	if got.Calls != 4 {
		t.Errorf("calls: want 4, got %d", got.Calls)
	}
	// 991 + 992; the chat row has a NULL task_id and COUNT(DISTINCT) skips NULLs.
	if got.Tasks != 2 {
		t.Errorf("tasks: want 2, got %d", got.Tasks)
	}
	if len(got.Agents) != 3 {
		t.Errorf("agents: want 3 distinct, got %v", got.Agents)
	}
	if got.LastUsed == nil {
		t.Error("last_used must be set")
	}

	miss, err := statistics.MissingSkillStats()
	if err != nil {
		t.Fatal(err)
	}
	var missCalls int
	for _, m := range miss {
		if m.Skill == missing {
			missCalls = m.Calls
		}
	}
	if missCalls != 2 {
		t.Errorf("missing calls: want 2, got %d", missCalls)
	}

	calls, err := NewSkillStoreWithDB(d).RecentSkillCalls(context.Background(), skillA, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 {
		t.Fatalf("recent calls: want 4, got %d", len(calls))
	}
	// newest first
	for i := 1; i < len(calls); i++ {
		if calls[i].TS.After(calls[i-1].TS) {
			t.Errorf("recent calls not newest-first at %d", i)
		}
	}

	byTask, err := statistics.SkillCallsByTask(991)
	if err != nil {
		t.Fatal(err)
	}
	var taskCalls int
	for _, s := range byTask {
		if s.Skill == skillA {
			taskCalls = s.Calls
		}
		if s.Skill == missing {
			t.Errorf("misses must not appear in SkillCallsByTask: %+v", s)
		}
	}
	if taskCalls != 2 {
		t.Errorf("task 991 calls: want 2, got %d", taskCalls)
	}
}

func TestSkillUsageEmptyGroupsAndRanking(t *testing.T) {
	pg, _ := initTestDB(t)
	d := &DB{Operator: pg.Operator}
	stats := NewStatisticsStoreWithDB(d)
	for _, query := range []func() ([]SkillStat, error){stats.SkillStats, stats.MissingSkillStats} {
		rows, err := query()
		require.NoError(t, err)
		require.Equal(t, []SkillStat{}, rows)
	}
	ledger := NewUsageStoreWithDB(d)
	for _, name := range []string{"beta", "alpha", "gamma", "gamma"} {
		for _, found := range []bool{true, false} {
			require.NoError(t, ledger.InsertSkillUsage(&SkillUsage{Skill: name, TaskID: 42, Found: found}))
		}
	}
	check := func(rows []SkillStat, tasks int) {
		t.Helper()
		require.Len(t, rows, 3)
		for i, name := range []string{"gamma", "alpha", "beta"} {
			require.Equal(t, name, rows[i].Skill)
			require.Equal(t, []string{}, rows[i].Agents)
			require.NotNil(t, rows[i].LastUsed)
			require.Equal(t, tasks, rows[i].Tasks)
		}
		require.Equal(t, 2, rows[0].Calls)
	}
	found, err := stats.SkillStats()
	require.NoError(t, err)
	check(found, 1)
	missing, err := stats.MissingSkillStats()
	require.NoError(t, err)
	check(missing, 0)
	byTask, err := stats.SkillCallsByTask(42)
	require.NoError(t, err)
	check(byTask, 0)
}
