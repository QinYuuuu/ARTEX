package statistics

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestStatisticsMergeLiveAndArchived(t *testing.T) {
	live := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	s := New(live, archives)
	now := time.Now().UTC()
	older := now.Add(-time.Hour)
	today := now.Format("2006-01-02")
	archived := []db.TaskArchiveAggregate{{
		TokenProfiles: []db.ProfileUsage{{ProfileName: "main", Calls: 2, Tasks: 1, InputTokens: 20, OutputTokens: 10, CacheReadTokens: 3, CacheWriteTokens: 4}},
		TokenDaily: []db.ProfileDayUsage{
			{ProfileName: "main", Date: today, InputTokens: 20, OutputTokens: 10, CacheReadTokens: 3},
			{ProfileName: "expired", Date: now.AddDate(0, 0, -400).Format("2006-01-02"), InputTokens: 999},
		},
		SkillStats:        []db.SkillStat{{Skill: "read", Calls: 2, Tasks: 1, Agents: []string{"worker", "planner"}, LastUsed: &now}},
		MissingSkillStats: []db.SkillStat{{Skill: "cold", Calls: 5, Agents: []string{"worker"}}},
		Tools:             map[string]int{"lookup": 3},
		FindingStats:      db.FindingStats{Total: 2, Pending: 1, Critical: 1, High: 1, VulnClasses: []string{"z", "a", ""}},
	}}
	archives.EXPECT().ArchivedTaskAggregates().Return(archived, nil).Times(6)
	live.EXPECT().UsageByProfile().Return([]db.ProfileUsage{
		{ProfileName: "main", Calls: 1, Tasks: 1, InputTokens: 5},
		{ProfileName: "other", InputTokens: 30},
	}, nil).Once()
	profiles, err := s.UsageByProfile()
	require.NoError(t, err)
	require.Equal(t, []db.ProfileUsage{
		{ProfileName: "main", Calls: 3, Tasks: 2, InputTokens: 25, OutputTokens: 10, CacheReadTokens: 3, CacheWriteTokens: 4},
		{ProfileName: "other", InputTokens: 30},
	}, profiles)

	live.EXPECT().UsageDaily(365).Return([]db.ProfileDayUsage{{ProfileName: "main", Date: today, InputTokens: 5}}, nil).Once()
	daily, err := s.UsageDaily(0)
	require.NoError(t, err)
	require.Equal(t, []db.ProfileDayUsage{{ProfileName: "main", Date: today, InputTokens: 25, OutputTokens: 10, CacheReadTokens: 3}}, daily)

	live.EXPECT().SkillStats().Return([]db.SkillStat{{Skill: "read", Calls: 1, Tasks: 1, Agents: []string{"worker"}, LastUsed: &older}}, nil).Once()
	skills, err := s.SkillStats()
	require.NoError(t, err)
	require.Equal(t, []db.SkillStat{{Skill: "read", Calls: 3, Tasks: 2, Agents: []string{"worker", "planner"}, LastUsed: &now}}, skills)

	live.EXPECT().MissingSkillStats().Return([]db.SkillStat{{Skill: "live", Calls: 4}}, nil).Once()
	missing, err := s.MissingSkillStats(1)
	require.NoError(t, err)
	require.Equal(t, archived[0].MissingSkillStats, missing, "apply the limit after merging and sorting")

	live.EXPECT().ToolUsageCounts().Return(map[string]int{"lookup": 2}, nil).Once()
	tools, err := s.ToolUsageCounts()
	require.NoError(t, err)
	require.Equal(t, map[string]int{"lookup": 5}, tools)

	live.EXPECT().FindingStats().Return(&db.FindingStats{Total: 1, Low: 1, VulnClasses: []string{"a"}, Tasks: []db.FindingTaskOption{{ID: 42}}}, nil).Once()
	findings, err := s.FindingStats()
	require.NoError(t, err)
	require.Equal(t, &db.FindingStats{Total: 3, Pending: 1, Critical: 1, High: 1, Low: 1, VulnClasses: []string{"a", "z"}, Tasks: []db.FindingTaskOption{{ID: 42}}}, findings)
}

func TestStatisticsLegacySkillsAndErrors(t *testing.T) {
	t.Run("legacy skill summary", func(t *testing.T) {
		live := mockdb.NewMockStatisticsStore(t)
		archives := mockdb.NewMockTaskArchiveStore(t)
		live.EXPECT().SkillStats().Return([]db.SkillStat{}, nil).Once()
		archives.EXPECT().ArchivedTaskAggregates().Return([]db.TaskArchiveAggregate{{Skills: map[string]int{"old": 3}}}, nil).Once()
		skills, err := New(live, archives).SkillStats()
		require.NoError(t, err)
		require.Len(t, skills, 1)
		require.Equal(t, "old", skills[0].Skill)
		require.Equal(t, 3, skills[0].Calls)
		require.Equal(t, 1, skills[0].Tasks)
	})
	for _, failArchive := range []bool{false, true} {
		name := "live error"
		if failArchive {
			name = "archive error"
		}
		t.Run(name, func(t *testing.T) {
			live := mockdb.NewMockStatisticsStore(t)
			archives := mockdb.NewMockTaskArchiveStore(t)
			failure := errors.New("read failed")
			if failArchive {
				live.EXPECT().UsageByProfile().Return([]db.ProfileUsage{}, nil).Once()
				archives.EXPECT().ArchivedTaskAggregates().Return(nil, failure).Once()
			} else {
				live.EXPECT().UsageByProfile().Return(nil, failure).Once()
			}
			_, err := New(live, archives).UsageByProfile()
			require.ErrorIs(t, err, failure)
		})
	}
}
