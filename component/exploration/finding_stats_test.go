package exploration

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestFindingStatsMergeLiveAndArchived(t *testing.T) {
	live := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	s := &service{findings: mockdb.NewMockFindingStore(t), statistics: live, archives: archives}
	live.EXPECT().FindingStats().Return(&db.FindingStats{
		Total: 1, Low: 1, VulnClasses: []string{"a"}, Tasks: []db.FindingTaskOption{{ID: 42}},
	}, nil).Once()
	archives.EXPECT().ArchivedTaskAggregates().Return([]db.TaskArchiveAggregate{{
		FindingStats: db.FindingStats{Total: 2, Pending: 1, Critical: 1, High: 1, VulnClasses: []string{"z", "a", ""}},
	}}, nil).Once()
	out, err := s.FindingStats(t.Context())
	require.NoError(t, err)
	require.Equal(t, &dto.FindingStats{
		Total: 3, Pending: 1, Critical: 1, High: 1, Low: 1,
		VulnClasses: []string{"a", "z"}, Tasks: []dto.FindingTaskOption{{ID: 42}},
	}, out)
}

func TestFindingStatsErrors(t *testing.T) {
	for _, source := range []string{"live", "archive"} {
		t.Run(source, func(t *testing.T) {
			live := mockdb.NewMockStatisticsStore(t)
			archives := mockdb.NewMockTaskArchiveStore(t)
			s := &service{findings: mockdb.NewMockFindingStore(t), statistics: live, archives: archives}
			failure := errors.New("read failed")
			if source == "live" {
				live.EXPECT().FindingStats().Return(nil, failure).Once()
			} else {
				live.EXPECT().FindingStats().Return(&db.FindingStats{}, nil).Once()
				archives.EXPECT().ArchivedTaskAggregates().Return(nil, failure).Once()
			}
			_, err := s.FindingStats(t.Context())
			require.ErrorIs(t, err, failure)
		})
	}
}

func TestFindingStatsPreserveNullAndEmptyTasks(t *testing.T) {
	for _, empty := range []bool{false, true} {
		live := mockdb.NewMockStatisticsStore(t)
		archives := mockdb.NewMockTaskArchiveStore(t)
		s := &service{findings: mockdb.NewMockFindingStore(t), statistics: live, archives: archives}
		record := &db.FindingStats{}
		want := &dto.FindingStats{}
		if empty {
			record.Tasks = []db.FindingTaskOption{}
			want.Tasks = []dto.FindingTaskOption{}
		}
		live.EXPECT().FindingStats().Return(record, nil).Once()
		archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
		out, err := s.FindingStats(t.Context())
		require.NoError(t, err)
		require.Equal(t, want, out)
	}
}
