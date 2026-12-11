// Package statistics provides tool execution history and usage statistics.
package statistics

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

type service struct {
	store db.ActivityStore
}

var _ component.Statistics = (*service)(nil)

func New(cfg *config.Config) (component.Statistics, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{store: pg.Activities()}, nil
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
