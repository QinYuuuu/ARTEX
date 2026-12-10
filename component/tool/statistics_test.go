package tool

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestStatisticsMergeAndErrors(t *testing.T) {
	live := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	s := &service{statistics: live, archives: archives}
	live.EXPECT().ToolUsageCounts().Return(map[string]int{"demo": 2}, nil).Once()
	archives.EXPECT().ArchivedTaskAggregates().Return([]db.TaskArchiveAggregate{{Tools: map[string]int{"demo": 3, "cold": 1}}}, nil).Once()
	out, err := s.toolUsageCounts()
	require.NoError(t, err)
	require.Equal(t, map[string]int{"demo": 5, "cold": 1}, out)
	failure := errors.New("read failed")
	live.EXPECT().ToolUsageCounts().Return(nil, failure).Once()
	_, err = s.toolUsageCounts()
	require.ErrorIs(t, err, failure)
	live.EXPECT().ToolUsageCounts().Return(map[string]int{}, nil).Once()
	archives.EXPECT().ArchivedTaskAggregates().Return(nil, failure).Once()
	_, err = s.toolUsageCounts()
	require.ErrorIs(t, err, failure)
}
