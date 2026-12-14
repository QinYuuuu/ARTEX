package db

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// MainSessionStore manages main_sessions.
type MainSessionStore interface {
	CurrentMainSeg(expID int64) (int, error)
	ListMainSessions(expID int64) ([]MainSession, error)
	NewMainSession(expID int64) (MainSession, error)
}

type mainSessionStore struct{ db *DB }

// NewMainSessionStore uses the initialized shared pool.
func NewMainSessionStore() MainSessionStore {
	return NewMainSessionStoreWithDB(GetDB())
}

// NewMainSessionStoreWithDB borrows the caller's database.
func NewMainSessionStoreWithDB(d *DB) MainSessionStore {
	if d == nil {
		return nil
	}
	return &mainSessionStore{db: d}
}

// MainSession is one resettable main-agent conversation segment of a task. Segment 0
// is the original session (implicit, never stored); further segments are created by
// "新建会话" to start the main agent on a clean transcript while the task's graph,
// assets and goal stay shared.
type MainSession struct {
	Seq       int       `json:"seq"`
	CreatedAt time.Time `json:"created_at"`
}

// CurrentMainSeg returns the highest main-session segment (0 when none created yet).
func (s *mainSessionStore) CurrentMainSeg(expID int64) (int, error) {
	var seg int
	err := s.db.Core.NewSelect().Table("main_sessions").ColumnExpr("COALESCE(MAX(seq),0)").
		Where("exploration_id = ?", expID).Scan(context.Background(), &seg)
	return seg, err
}

// ListMainSessions returns every main-session segment newest-first, always including
// the implicit original segment 0. Segment 0 carries no stored timestamp.
func (s *mainSessionStore) ListMainSessions(expID int64) ([]MainSession, error) {
	var out []MainSession
	err := s.db.Core.NewSelect().Table("main_sessions").Column("seq", "created_at").
		Where("exploration_id = ?", expID).Order("seq DESC").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return append(out, MainSession{Seq: 0}), nil
}

// NewMainSession creates the next main-session segment (seq = current+1) and returns
// it. It touches only main_sessions — the task's exploration graph/assets/goal are
// untouched, so the new session starts with a clean transcript over the same task.
func (s *mainSessionStore) NewMainSession(expID int64) (MainSession, error) {
	next := s.db.Core.NewSelect().Table("main_sessions").ColumnExpr("COALESCE(MAX(seq),0) + 1").
		Where("exploration_id = ?", expID)
	values := map[string]any{"exploration_id": expID, "seq": bun.SafeQuery("(?)", next)}
	var m MainSession
	err := s.db.Core.NewInsert().Table("main_sessions").Model(&values).Returning("seq, created_at").Scan(context.Background(), &m)
	return m, err
}
