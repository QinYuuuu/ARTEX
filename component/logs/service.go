// Package logs combines the live log ring with persisted history.
package logs

import (
	"context"
	"fmt"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/Autumn-27/artex/internal/logruntime"
)

type service struct {
	store   db.LogStore
	runtime logruntime.Reader
}

var _ component.Logs = (*service)(nil)

func New(cfg *config.Config) (component.Logs, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{store: db.NewLogStoreWithDB(pg), runtime: logruntime.Get()}, nil
}

func (s *service) Recent(_ context.Context, since int64, limit int) dto.LogPage {
	return s.runtime.Recent(since, limit)
}

func (s *service) History(ctx context.Context, before int64, limit int) (dto.LogHistory, error) {
	out := dto.LogHistory{Items: []dto.LogLine{}}
	if s.store == nil {
		return out, nil
	}
	if limit > 500 {
		limit = 500
	}
	var rows []*db.DBLog
	var err error
	if before <= 0 {
		rows, err = s.store.Recent(ctx, limit)
	} else {
		rows, err = s.store.Before(ctx, before, limit)
	}
	if err != nil {
		return dto.LogHistory{}, fmt.Errorf("db: %w", err)
	}
	for _, row := range rows {
		out.Items = append(out.Items, dto.LogLine{DBID: row.ID, TS: row.CreatedAt.Format(time.RFC3339), Level: row.Level, Tag: row.Tag, Text: row.Text})
	}
	out.HasMore = len(rows) == limit
	return out, nil
}

func (s *service) OpenStream(_ context.Context, since int64) dto.LogStream {
	return s.runtime.Open(since)
}

func (s *service) Next(ctx context.Context, id uint64) (dto.LogLine, error) {
	return s.runtime.Next(ctx, id)
}

func (s *service) CloseStream(id uint64) { s.runtime.Close(id) }
