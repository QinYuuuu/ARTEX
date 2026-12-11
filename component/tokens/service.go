// Package tokens assembles token consumption reports.
package tokens

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

type service struct {
	store    db.TokenStore
	live     db.StatisticsStore
	archives db.TaskArchiveStore
}

var _ component.Tokens = (*service)(nil)

func New(cfg *config.Config) (component.Tokens, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{}
	if pg != nil {
		s.store = db.NewTokenStoreWithDB(pg)
		s.live = db.NewStatisticsStoreWithDB(pg)
		s.archives = db.NewTaskArchiveStoreWithDB(pg)
	}
	return s, nil
}

func (s *service) Daily(ctx context.Context, days int) ([]dto.DailyTokenBucket, error) {
	out := []dto.DailyTokenBucket{}
	if s.store == nil {
		return out, nil
	}
	if days <= 0 {
		days = 30
	}
	rows, err := s.store.Daily(ctx, days)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out = append(out, dto.DailyTokenBucket(row))
	}
	return out, nil
}

func (s *service) Conversations(ctx context.Context) ([]dto.ConvTokenSummary, error) {
	out := []dto.ConvTokenSummary{}
	if s.store == nil {
		return out, nil
	}
	rows, err := s.store.Conversations(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out = append(out, dto.ConvTokenSummary(row))
	}
	return out, nil
}

func (s *service) Usage(ctx context.Context, days int) (dto.UsageReport, error) {
	out := dto.UsageReport{ByProfile: []dto.ProfileUsage{}, Daily: []dto.ProfileDayUsage{}}
	if s.live == nil {
		return out, nil
	}
	profiles, err := s.usageByProfile()
	if err != nil {
		return dto.UsageReport{}, err
	}
	daily, err := s.usageDaily(days)
	if err != nil {
		return dto.UsageReport{}, err
	}
	out.ByProfile, out.Daily = profiles, daily
	return out, nil
}
