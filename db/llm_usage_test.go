package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLLMUsageAggregates(t *testing.T) {
	d, _ := initTestDB(t)
	pg := &DB{Operator: d.Operator}
	store, stats, judge := NewLLMStoreWithDB(pg), NewStatisticsStoreWithDB(pg), NewInterceptStoreWithDB(pg)
	require.NoError(t, store.EnsureLLMUsageTable())
	profiles, err := stats.UsageByProfile()
	require.NoError(t, err)
	require.Equal(t, []ProfileUsage{}, profiles)
	daily, err := stats.UsageDaily(0)
	require.NoError(t, err)
	require.Equal(t, []ProfileDayUsage{}, daily)
	usage, err := judge.JudgeUsageStats(0)
	require.NoError(t, err)
	require.Equal(t, JudgeUsage{Daily: []JudgeDayUsage{}}, usage)
	require.NoError(t, store.InsertLLMUsage(&LLMUsage{ExplorationID: -1}))
	var empty bool
	require.NoError(t, d.BunDB.DB.QueryRow(`SELECT task_id IS NULL AND exploration_id IS NULL AND worker IS NULL
        AND model IS NULL AND profile_name IS NULL AND status='' FROM llm_usage`).Scan(&empty))
	require.True(t, empty)
	for _, u := range []LLMUsage{
		{TaskID: "7", Worker: "judge", ProfileName: "p", Model: "m", InputTokens: 4, OutputTokens: 5, CacheRead: 6, CacheWrite: 7, Status: "error"},
		{TaskID: "7", Worker: "judge", ProfileName: "p", Model: "m", InputTokens: 1, OutputTokens: 2, CacheRead: 3, CacheWrite: 4, Status: "ok"},
		{TaskID: "70", Worker: "main", ProfileName: "p", Model: "m", InputTokens: 10},
		{TaskID: "7", Worker: "main", InputTokens: 2},
	} {
		require.NoError(t, store.InsertLLMUsage(&u))
	}
	require.Error(t, store.InsertLLMUsage(&LLMUsage{Model: "m\x00"}))
	// Choose dates relative to the database clock, independent of the client time zone.
	var day string
	require.NoError(t, d.BunDB.DB.QueryRow(`UPDATE llm_usage SET ts=date_trunc('day',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' - interval '1 hour'
        WHERE status='error' RETURNING to_char(ts AT TIME ZONE 'UTC','YYYY-MM-DD')`).Scan(&day))
	_, err = d.BunDB.DB.Exec("UPDATE llm_usage SET ts=now()-interval '40 days' WHERE status <> 'error'")
	require.NoError(t, err)
	models, err := store.TokenByModel("7")
	require.NoError(t, err)
	require.Equal(t, []ModelTokenStat{
		{Model: "m", Calls: 2, InputTokens: 5, OutputTokens: 7, CacheReadTokens: 9, CacheWriteTokens: 11},
		{Model: "(unknown)", Calls: 1, InputTokens: 2},
	}, models)
	profiles, err = stats.UsageByProfile()
	require.NoError(t, err)
	require.Equal(t, []ProfileUsage{
		{ProfileName: "p", Calls: 3, Tasks: 2, InputTokens: 15, OutputTokens: 7, CacheReadTokens: 9, CacheWriteTokens: 11},
		{Calls: 2, Tasks: 1, InputTokens: 2},
	}, profiles)
	daily, err = stats.UsageDaily(2)
	require.NoError(t, err)
	require.Equal(t, []ProfileDayUsage{{ProfileName: "p", Date: day, InputTokens: 4, OutputTokens: 5, CacheReadTokens: 6}}, daily)
	daily, err = stats.UsageDaily(0)
	require.NoError(t, err)
	require.Len(t, daily, 3)
	require.Equal(t, day, daily[2].Date)
	usage, err = judge.JudgeUsageStats(0)
	require.NoError(t, err)
	require.Equal(t, JudgeUsage{Calls: 2, InputTokens: 5, OutputTokens: 7, CacheReadTokens: 9, CacheWriteTokens: 11,
		Daily: []JudgeDayUsage{{Date: day, Calls: 1, InputTokens: 4, OutputTokens: 5}}}, usage)
}
