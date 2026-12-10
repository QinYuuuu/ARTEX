package skill

import (
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestSkillStatisticsMergeLiveAndArchived(t *testing.T) {
	live := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	s := &service{statistics: live, archives: archives, store: mockdb.NewMockSkillStore(t)}
	now := time.Now().UTC()
	older := now.Add(-time.Hour)
	archived := []db.TaskArchiveAggregate{{
		SkillStats:        []db.SkillStat{{Skill: "read", Calls: 2, Tasks: 1, Agents: []string{"worker", "planner"}, LastUsed: &now}},
		MissingSkillStats: []db.SkillStat{{Skill: "cold", Calls: 5, Agents: []string{"worker"}}},
	}}
	archives.EXPECT().ArchivedTaskAggregates().Return(archived, nil).Twice()
	live.EXPECT().SkillStats().Return([]db.SkillStat{{Skill: "read", Calls: 1, Tasks: 1, Agents: []string{"worker"}, LastUsed: &older}}, nil).Once()
	skills, err := s.skillStats()
	require.NoError(t, err)
	require.Equal(t, []db.SkillStat{{Skill: "read", Calls: 3, Tasks: 2, Agents: []string{"worker", "planner"}, LastUsed: &now}}, skills)

	live.EXPECT().MissingSkillStats().Return([]db.SkillStat{{Skill: "live", Calls: 4}}, nil).Once()
	missing, err := s.Missing(t.Context(), 1)
	require.NoError(t, err)
	require.Equal(t, archived[0].MissingSkillStats, missing, "apply the limit after merging and sorting")

}

func TestSkillStatisticsLegacy(t *testing.T) {
	t.Run("legacy skill summary", func(t *testing.T) {
		live := mockdb.NewMockStatisticsStore(t)
		archives := mockdb.NewMockTaskArchiveStore(t)
		live.EXPECT().SkillStats().Return([]db.SkillStat{}, nil).Once()
		archives.EXPECT().ArchivedTaskAggregates().Return([]db.TaskArchiveAggregate{{Skills: map[string]int{"old": 3}}}, nil).Once()
		skills, err := (&service{statistics: live, archives: archives}).skillStats()
		require.NoError(t, err)
		require.Len(t, skills, 1)
		require.Equal(t, "old", skills[0].Skill)
		require.Equal(t, 3, skills[0].Calls)
		require.Equal(t, 1, skills[0].Tasks)
	})
}
