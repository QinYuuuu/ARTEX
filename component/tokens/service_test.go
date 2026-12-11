package tokens

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestUsageUsesCombinedStatisticsAndPropagatesFailures(t *testing.T) {
	stats := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Twice()
	s := &service{live: stats, archives: archives}
	profiles := []dto.ProfileUsage{{ProfileName: "default", InputTokens: 20}}
	daily := []dto.ProfileDayUsage{{ProfileName: "default", Date: "2026-01-01", InputTokens: 20}}
	stats.EXPECT().UsageByProfile().Return(profiles, nil).Once()
	stats.EXPECT().UsageDaily(30).Return(daily, nil).Once()
	out, err := s.Usage(t.Context(), 30)
	require.NoError(t, err)
	require.Equal(t, dto.UsageReport{ByProfile: profiles, Daily: daily}, out)
	failure := errors.New("archive unavailable")
	stats.EXPECT().UsageByProfile().Return(nil, failure).Once()
	_, err = s.Usage(t.Context(), 30)
	require.ErrorIs(t, err, failure)
}

func TestDailyDefaultsAndRecordMapping(t *testing.T) {
	for _, days := range []int{0, -3, 30, 7} {
		store := mockdb.NewMockTokenStore(t)
		s := &service{store: store}
		wantDays := days
		if wantDays <= 0 {
			wantDays = 30
		}
		store.EXPECT().Daily(t.Context(), wantDays).Return([]db.DailyTokenBucket{{Day: "2026-01-02", InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30}}, nil).Once()
		out, err := s.Daily(t.Context(), days)
		require.NoError(t, err)
		require.Equal(t, []dto.DailyTokenBucket{{Day: "2026-01-02", InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30}}, out)
	}
}

func TestConversationMappingPreservesNullProfileAndTimestamp(t *testing.T) {
	store := mockdb.NewMockTokenStore(t)
	s := &service{store: store}
	id := int64(42)
	rows := []db.ConvTokenSummary{
		{CreatedAt: "2026-01-02 03:04:05+00"},
		{LLMProfileID: &id, CreatedAt: "2026-01-03 03:04:05.123456+00", InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4},
	}
	store.EXPECT().Conversations(t.Context()).Return(rows, nil).Once()
	out, err := s.Conversations(t.Context())
	require.NoError(t, err)
	require.Equal(t, []dto.ConvTokenSummary{dto.ConvTokenSummary(rows[0]), dto.ConvTokenSummary(rows[1])}, out)
}

func TestEmptyReportsAndQueryFailures(t *testing.T) {
	s := &service{}
	daily, err := s.Daily(t.Context(), 30)
	require.NoError(t, err)
	require.Equal(t, []dto.DailyTokenBucket{}, daily)
	conversations, err := s.Conversations(t.Context())
	require.NoError(t, err)
	require.Equal(t, []dto.ConvTokenSummary{}, conversations)
	usage, err := s.Usage(t.Context(), 365)
	require.NoError(t, err)
	require.Equal(t, dto.UsageReport{ByProfile: []dto.ProfileUsage{}, Daily: []dto.ProfileDayUsage{}}, usage)

	store := mockdb.NewMockTokenStore(t)
	s.store = store
	store.EXPECT().Daily(t.Context(), 30).Return(nil, nil).Once()
	daily, err = s.Daily(t.Context(), 30)
	require.NoError(t, err)
	require.Equal(t, []dto.DailyTokenBucket{}, daily)
	store.EXPECT().Conversations(t.Context()).Return(nil, nil).Once()
	conversations, err = s.Conversations(t.Context())
	require.NoError(t, err)
	require.Equal(t, []dto.ConvTokenSummary{}, conversations)
	failure := errors.New("read failed")
	store.EXPECT().Daily(t.Context(), 30).Return(nil, failure).Once()
	_, err = s.Daily(t.Context(), 30)
	require.ErrorIs(t, err, failure)
	store.EXPECT().Conversations(t.Context()).Return(nil, failure).Once()
	_, err = s.Conversations(t.Context())
	require.ErrorIs(t, err, failure)
	stats := mockdb.NewMockStatisticsStore(t)
	s.live = stats
	archives := mockdb.NewMockTaskArchiveStore(t)
	archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
	s.archives = archives
	stats.EXPECT().UsageByProfile().Return([]dto.ProfileUsage{}, nil).Once()
	stats.EXPECT().UsageDaily(7).Return(nil, failure).Once()
	_, err = s.Usage(t.Context(), 7)
	require.ErrorIs(t, err, failure)
}
