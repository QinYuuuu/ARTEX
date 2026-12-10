package statisticsquery

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/statistics"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

type service struct {
	store      db.CommandStore
	statistics component.Statistics
}

func New(cfg *config.Config) (component.StatisticsQuery, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{store: pg.Commands()}
	if pg != nil {
		s.statistics = statistics.New(db.NewStatisticsStoreWithDB(pg), db.NewTaskArchiveStoreWithDB(pg))
	}
	return s, nil
}

func (s *service) Commands(ctx context.Context, in dto.CommandFilter) (dto.CommandPage, error) {
	if s.store == nil {
		return dto.CommandPage{}, apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	rows, total, err := s.store.ListCommands(in.ExplorationID, in.Query, in.Page, in.Size)
	if err != nil {
		return dto.CommandPage{}, err
	}
	out := dto.CommandPage{Commands: make([]dto.CommandRecord, 0, len(rows)), Total: total}
	for _, row := range rows {
		out.Commands = append(out.Commands, dto.CommandRecord(row))
	}
	return out, nil
}
func (s *service) Tools(ctx context.Context, in dto.CommandFilter) ([]dto.ToolStat, error) {
	out := []dto.ToolStat{}
	if s.store == nil {
		return out, nil
	}
	rows, err := s.store.ToolStats(in.ExplorationID, in.Query)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out = append(out, dto.ToolStat(row))
	}
	return out, nil
}
func (s *service) Usage(ctx context.Context, days int) (dto.UsageReport, error) {
	out := dto.UsageReport{ByProfile: []dto.ProfileUsage{}, Daily: []dto.ProfileDayUsage{}}
	if s.statistics == nil {
		return out, nil
	}
	profiles, err := s.statistics.UsageByProfile()
	if err != nil {
		return dto.UsageReport{}, err
	}
	daily, err := s.statistics.UsageDaily(days)
	if err != nil {
		return dto.UsageReport{}, err
	}
	out.ByProfile, out.Daily = profiles, daily
	return out, nil
}
