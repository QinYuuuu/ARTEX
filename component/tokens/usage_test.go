package tokens

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestUsagePropagatesArchiveErrors(t *testing.T) {
	for _, stage := range []string{"profiles", "daily"} {
		t.Run(stage, func(t *testing.T) {
			live := mockdb.NewMockStatisticsStore(t)
			archives := mockdb.NewMockTaskArchiveStore(t)
			s := &service{live: live, archives: archives}
			failure := errors.New("archive unavailable")
			live.EXPECT().UsageByProfile().Return([]db.ProfileUsage{}, nil).Once()
			if stage == "daily" {
				archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
				live.EXPECT().UsageDaily(30).Return([]db.ProfileDayUsage{}, nil).Once()
			}
			archives.EXPECT().ArchivedTaskAggregates().Return(nil, failure).Once()
			_, err := s.Usage(t.Context(), 30)
			require.ErrorIs(t, err, failure)
		})
	}
}

func TestUsageMergesLiveAndArchived(t *testing.T) {
	live := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	s := &service{live: live, archives: archives}
	now := time.Now().UTC()
	today := now.Format("2006-01-02")
	archived := []db.TaskArchiveAggregate{{
		TokenProfiles: []db.ProfileUsage{{ProfileName: "main", Calls: 2, Tasks: 1, InputTokens: 20, OutputTokens: 10, CacheReadTokens: 3, CacheWriteTokens: 4}},
		TokenDaily: []db.ProfileDayUsage{
			{ProfileName: "main", Date: today, InputTokens: 20, OutputTokens: 10, CacheReadTokens: 3},
			{ProfileName: "expired", Date: now.AddDate(0, 0, -400).Format("2006-01-02"), InputTokens: 999},
		},
	}}
	archives.EXPECT().ArchivedTaskAggregates().Return(archived, nil).Twice()
	live.EXPECT().UsageByProfile().Return([]db.ProfileUsage{
		{ProfileName: "main", Calls: 1, Tasks: 1, InputTokens: 5},
		{ProfileName: "other", InputTokens: 30},
	}, nil).Once()
	live.EXPECT().UsageDaily(365).Return([]db.ProfileDayUsage{{ProfileName: "main", Date: today, InputTokens: 5}}, nil).Once()
	out, err := s.Usage(t.Context(), 0)
	require.NoError(t, err)
	require.Equal(t, []dto.ProfileUsage{
		{ProfileName: "main", Calls: 3, Tasks: 2, InputTokens: 25, OutputTokens: 10, CacheReadTokens: 3, CacheWriteTokens: 4},
		{ProfileName: "other", InputTokens: 30},
	}, out.ByProfile)
	require.Equal(t, []dto.ProfileDayUsage{{ProfileName: "main", Date: today, InputTokens: 25, OutputTokens: 10, CacheReadTokens: 3}}, out.Daily)
}
