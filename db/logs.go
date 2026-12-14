package db

import (
	"context"
	"slices"
	"time"
)

// DBLog is one persisted backend log row from the server_logs table.
type DBLog struct {
	ID        int64
	CreatedAt time.Time
	Level     string
	Tag       string
	Text      string
}

// LogStore borrows the shared pool for backend log persistence and history.
type LogStore interface {
	Append(context.Context, string, string, string) (int64, error)
	Recent(context.Context, int) ([]*DBLog, error)
	Before(context.Context, int64, int) ([]*DBLog, error)
}

type logStore struct{ db *DB }

var _ LogStore = (*logStore)(nil)

func NewLogStore() LogStore { return NewLogStoreWithDB(GetDB()) }

func NewLogStoreWithDB(pg *DB) LogStore {
	if pg == nil {
		return nil
	}
	return &logStore{db: pg}
}

func (s *logStore) Append(ctx context.Context, level, tag, text string) (int64, error) {
	values := map[string]any{"level": level, "tag": tag, "text": text}
	var id int64
	err := s.db.Core.NewInsert().Model(&values).Table("server_logs").Returning("id").Scan(ctx, &id)
	return id, err
}

func (s *logStore) Recent(ctx context.Context, limit int) ([]*DBLog, error) {
	return s.read(ctx, nil, limit)
}

func (s *logStore) Before(ctx context.Context, before int64, limit int) ([]*DBLog, error) {
	return s.read(ctx, &before, limit)
}

func (s *logStore) read(ctx context.Context, before *int64, limit int) ([]*DBLog, error) {
	q := s.db.Core.NewSelect().Table("server_logs").Column("id", "created_at", "level", "tag", "text")
	if before != nil {
		q.Where("id < ?", *before)
	}
	// Bun omits non-positive Limit values. Let PostgreSQL handle zero and negative limits.
	var rows []*DBLog
	if err := q.OrderExpr("id DESC LIMIT ?", limit).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	slices.Reverse(rows)
	return rows, nil
}
