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
	return s.read(ctx, 0, limit, false)
}

func (s *logStore) Before(ctx context.Context, before int64, limit int) ([]*DBLog, error) {
	return s.read(ctx, before, limit, true)
}

func (s *logStore) read(ctx context.Context, before int64, limit int, filter bool) ([]*DBLog, error) {
	query := "SELECT id, created_at, level, tag, text FROM server_logs"
	args := []any{}
	if filter {
		query += " WHERE id < ?"
		args = append(args, before)
	}
	// Keep PostgreSQL LIMIT semantics for zero and negative values; Bun's Limit(0)
	// omits the clause, which would change the existing HTTP contract.
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	var rows []*DBLog
	if err := s.db.Core.NewRaw(query, args...).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	slices.Reverse(rows)
	return rows, nil
}

// Legacy callers delegate to the same Store implementation.
func (d *DB) InsertLog(level, tag, text string) (int64, error) {
	return NewLogStoreWithDB(d).Append(context.Background(), level, tag, text)
}

func (d *DB) RecentLogs(limit int) ([]*DBLog, error) {
	return NewLogStoreWithDB(d).Recent(context.Background(), limit)
}

func (d *DB) ListLogsBefore(before int64, limit int) ([]*DBLog, error) {
	return NewLogStoreWithDB(d).Before(context.Background(), before, limit)
}
