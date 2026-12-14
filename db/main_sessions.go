package db

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// MainSessionStore manages main_sessions for one exploration.
type MainSessionStore interface {
	CurrentMainSeg() (int, error)
	ListMainSessions() ([]MainSession, error)
	NewMainSession() (MainSession, error)
}

type mainSessionStore struct{ explorationScope }

// NewMainSessionStore uses the initialized shared pool.
func NewMainSessionStore(id int64) MainSessionStore { return GetDB().MainSessions(id) }

func (d *DB) MainSessions(id int64) MainSessionStore {
	if d == nil {
		return nil
	}
	return &mainSessionStore{explorationScope{db: d, expID: id}}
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
func (s *mainSessionStore) CurrentMainSeg() (int, error) {
	var seg int
	err := s.db.Core.NewSelect().Table("main_sessions").ColumnExpr("COALESCE(MAX(seq),0)").
		Where("exploration_id = ?", s.expID).Scan(context.Background(), &seg)
	return seg, err
}

// ListMainSessions returns every main-session segment newest-first, always including
// the implicit original segment 0. Segment 0 carries no stored timestamp.
func (s *mainSessionStore) ListMainSessions() ([]MainSession, error) {
	var out []MainSession
	err := s.db.Core.NewSelect().Table("main_sessions").Column("seq", "created_at").
		Where("exploration_id = ?", s.expID).Order("seq DESC").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return append(out, MainSession{Seq: 0}), nil
}

// NewMainSession creates the next main-session segment (seq = current+1) and returns
// it. It touches only main_sessions — the task's exploration graph/assets/goal are
// untouched, so the new session starts with a clean transcript over the same task.
func (s *mainSessionStore) NewMainSession() (MainSession, error) {
	next := s.db.Core.NewSelect().Table("main_sessions").ColumnExpr("COALESCE(MAX(seq),0) + 1").
		Where("exploration_id = ?", s.expID)
	values := map[string]any{"exploration_id": s.expID, "seq": bun.SafeQuery("(?)", next)}
	var m MainSession
	err := s.db.Core.NewInsert().Table("main_sessions").Model(&values).Returning("seq, created_at").Scan(context.Background(), &m)
	return m, err
}
