package db

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskArchiveStatisticsQueries(t *testing.T) {
	d, _ := initTestDB(t)
	ledger := NewUsageStoreWithDB(d)
	require.NoError(t, d.EnsureLLMUsageTable())
	task, err := NewTaskStoreWithDB(d).CreateTaskWithOptions("archive statistics", "fixture", TaskCreateOptions{})
	require.NoError(t, err)
	reader := &taskArchiveStoreImpl{db: d}
	tx, err := d.Core.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback()
	emptyTokens, err := reader.archiveTaskTokenStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, TaskArchiveTokenTotals{}, emptyTokens.Totals)
	require.Empty(t, emptyTokens.Profiles)
	require.Empty(t, emptyTokens.Daily)
	for _, found := range []bool{true, false} {
		emptySkills, err := reader.archiveTaskSkillStatistics(t.Context(), tx, task.ID, task.ExplorationID, found)
		require.NoError(t, err)
		require.Empty(t, emptySkills)
	}
	emptyTools, err := reader.archiveTaskToolCounts(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Empty(t, emptyTools)
	emptyFindings, err := reader.archiveTaskFindingStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Empty(t, emptyFindings.Counts)
	require.Zero(t, emptyFindings.Summary.Total)
	require.Empty(t, emptyFindings.Summary.VulnClasses)

	for _, usage := range []LLMUsage{
		{TaskID: fmt.Sprint(task.ID), ExplorationID: task.ExplorationID, ProfileName: "profile", InputTokens: 11, OutputTokens: 7, CacheRead: 3, CacheWrite: 2},
		{ExplorationID: task.ExplorationID, ProfileName: "profile", InputTokens: 5, OutputTokens: 4, CacheRead: 2, CacheWrite: 1},
		{TaskID: "unrelated", ExplorationID: task.ExplorationID + 100, ProfileName: "other", InputTokens: 999},
	} {
		require.NoError(t, d.InsertLLMUsage(&usage))
	}
	// A timestamp crossing midnight outside UTC verifies daily bucketing.
	_, err = d.Exec(`UPDATE llm_usage SET ts='2026-01-02T01:00:00+08:00'`)
	require.NoError(t, err)
	for _, usage := range []SkillUsage{
		{TaskID: task.ID, ExplorationID: task.ExplorationID, Skill: "known", AgentKey: "worker", Found: true},
		{ExplorationID: task.ExplorationID, Skill: "known", AgentKey: "planner", Found: true},
		{TaskID: task.ID, Skill: "missing", Found: false},
		{TaskID: task.ID + 100, ExplorationID: task.ExplorationID + 100, Skill: "unrelated", Found: true},
	} {
		require.NoError(t, ledger.InsertSkillUsage(&usage))
	}
	for _, usage := range []ToolUsage{
		{TaskID: task.ID, ExplorationID: task.ExplorationID, ToolKey: "tool"},
		{ExplorationID: task.ExplorationID, ToolKey: "tool"},
		{TaskID: task.ID + 100, ExplorationID: task.ExplorationID + 100, ToolKey: "unrelated"},
	} {
		require.NoError(t, ledger.InsertToolUsage(&usage))
	}
	_, err = d.AddFinding(task.ID, 0, "class", "first", SeverityHigh, "", "", "worker", nil)
	require.NoError(t, err)
	second, err := d.AddFinding(task.ID, 0, "class", "second", SeverityLow, "", "", "worker", nil)
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE findings SET status='confirmed' WHERE id=$1`, second)
	require.NoError(t, err)
	_, err = d.AddFinding(0, 0, "unrelated", "outside task", SeverityCritical, "", "", "worker", nil)
	require.NoError(t, err)

	tokens, err := reader.archiveTaskTokenStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	skills, err := reader.archiveTaskSkillStatistics(t.Context(), tx, task.ID, task.ExplorationID, true)
	require.NoError(t, err)
	missingSkills, err := reader.archiveTaskSkillStatistics(t.Context(), tx, task.ID, task.ExplorationID, false)
	require.NoError(t, err)
	tools, err := reader.archiveTaskToolCounts(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	findings, err := reader.archiveTaskFindingStatistics(t.Context(), tx, task.ID, task.ExplorationID)
	require.NoError(t, err)
	require.Equal(t, TaskArchiveTokenTotals{Calls: 2, InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5, CacheWriteTokens: 3}, tokens.Totals)
	require.Equal(t, []ProfileUsage{{ProfileName: "profile", Calls: 2, Tasks: 1, InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5, CacheWriteTokens: 3}}, tokens.Profiles)
	require.Equal(t, []ProfileDayUsage{{ProfileName: "profile", Date: "2026-01-01", InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5}}, tokens.Daily)
	require.Len(t, skills, 1)
	require.Equal(t, "known", skills[0].Skill)
	require.Equal(t, 2, skills[0].Calls)
	require.Equal(t, 1, skills[0].Tasks)
	require.ElementsMatch(t, []string{"worker", "planner"}, skills[0].Agents)
	require.NotNil(t, skills[0].LastUsed)
	require.WithinDuration(t, time.Now(), *skills[0].LastUsed, time.Minute)
	require.Len(t, missingSkills, 1)
	require.Equal(t, "missing", missingSkills[0].Skill)
	require.Equal(t, 1, missingSkills[0].Calls)
	require.Zero(t, missingSkills[0].Tasks)
	require.Equal(t, []string{}, missingSkills[0].Agents)
	require.Equal(t, []TaskArchiveCount{{Name: "tool", Count: 2}}, tools)
	require.ElementsMatch(t, []TaskArchiveCount{{Name: "high", Count: 1}, {Name: "low", Count: 1}}, findings.Counts)
	require.Equal(t, FindingStats{Total: 2, Pending: 1, High: 1, Low: 1, VulnClasses: []string{"class"}}, findings.Summary)
}
