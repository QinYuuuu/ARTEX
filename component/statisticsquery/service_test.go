package statisticsquery

import (
	"errors"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestCommandsAndToolsPreserveRecordsAndErrors(t *testing.T) {
	store := mockdb.NewMockCommandStore(t)
	s := &service{store: store}
	id := int64(42)
	in := dto.CommandFilter{ExplorationID: &id, Query: "read", Page: 2, Size: 10}
	row := db.CommandRecord{ID: 9, ExpID: id, Worker: "main", Tool: "read", Command: "{}", Output: "result", IsError: true, CreatedAt: time.Now().UTC()}
	store.EXPECT().ListCommands(&id, "read", 2, 10).Return([]db.CommandRecord{row}, 21, nil).Once()
	page, err := s.Commands(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, dto.CommandPage{Commands: []dto.CommandRecord{dto.CommandRecord(row)}, Total: 21}, page)
	store.EXPECT().ToolStats(&id, "read").Return([]db.ToolStat{{Tool: "read", Total: 21, Errors: 3}}, nil).Once()
	stats, err := s.Tools(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, []dto.ToolStat{{Tool: "read", Total: 21, Errors: 3}}, stats)
	failure := errors.New("query failed")
	store.EXPECT().ListCommands(&id, "read", 2, 10).Return(nil, 0, failure).Once()
	_, err = s.Commands(t.Context(), in)
	require.ErrorIs(t, err, failure)
}

func TestUsageUsesCombinedStatisticsAndPropagatesFailures(t *testing.T) {
	stats := mockcomponent.NewMockStatistics(t)
	s := &service{statistics: stats}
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

func TestStatisticsWithoutDatabaseRemainEmptyArrays(t *testing.T) {
	s := &service{}
	tools, err := s.Tools(t.Context(), dto.CommandFilter{})
	require.NoError(t, err)
	require.Equal(t, []dto.ToolStat{}, tools)
	usage, err := s.Usage(t.Context(), 365)
	require.NoError(t, err)
	require.Equal(t, dto.UsageReport{ByProfile: []dto.ProfileUsage{}, Daily: []dto.ProfileDayUsage{}}, usage)
}
