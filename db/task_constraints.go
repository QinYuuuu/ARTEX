package db

import (
	"context"
	"fmt"
	"time"
)

// TaskConstraintStore manages task_constraints.
type TaskConstraintStore interface {
	ListConstraints(expID int64) ([]Constraint, error)
	AddConstraint(expID int64, kind, text, origin string) (int64, error)
	UpdateConstraint(expID, id int64, kind, text string) error
	DeleteConstraint(expID, id int64) error
}

type taskConstraintStore struct{ db *DB }

// NewTaskConstraintStore uses the initialized shared pool.
func NewTaskConstraintStore() TaskConstraintStore {
	return NewTaskConstraintStoreWithDB(GetDB())
}

// NewTaskConstraintStoreWithDB borrows the caller's database.
func NewTaskConstraintStoreWithDB(d *DB) TaskConstraintStore {
	if d == nil {
		return nil
	}
	return &taskConstraintStore{db: d}
}

// Constraint is one operator-authored operation constraint for a task: kind=allow
// (permitted operations) or kind=deny (forbidden operations), free-text. Stored in
// task_constraints, keyed by exploration_id (cascades with the exploration).
type Constraint struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"` // allow | deny
	Text      string    `json:"text"`
	Origin    string    `json:"origin,omitempty"` // goals | human | system
	CreatedAt time.Time `json:"created_at"`
}

// ListConstraints returns this exploration's constraints, allow before deny, oldest
// first within each group (stable render order for the prompt block + UI).
func (s *taskConstraintStore) ListConstraints(expID int64) ([]Constraint, error) {
	var out []Constraint
	err := s.db.Core.NewSelect().Table("task_constraints").Column("id", "kind", "text", "origin", "created_at").
		Where("exploration_id = ?", expID).OrderExpr("(kind = 'deny')").Order("id").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AddConstraint inserts one constraint (kind must be allow|deny) and returns its id.
func (s *taskConstraintStore) AddConstraint(expID int64, kind, text, origin string) (int64, error) {
	if kind != "allow" && kind != "deny" {
		return 0, fmt.Errorf("kind 必须是 allow 或 deny")
	}
	if origin == "" {
		origin = "system"
	}
	if err := postgresTextError(text, origin); err != nil {
		return 0, err
	}
	values := map[string]any{"exploration_id": expID, "kind": kind, "text": text, "origin": origin}
	var id int64
	err := s.db.Core.NewInsert().Table("task_constraints").Model(&values).Returning("id").Scan(context.Background(), &id)
	return id, err
}

// UpdateConstraint rewrites a constraint's kind + text; scoped to this exploration.
// Returns an error if no such constraint exists.
func (s *taskConstraintStore) UpdateConstraint(expID, id int64, kind, text string) error {
	if kind != "allow" && kind != "deny" {
		return fmt.Errorf("kind 必须是 allow 或 deny")
	}
	if err := postgresTextError(text); err != nil {
		return err
	}
	res, err := s.db.Core.NewUpdate().Table("task_constraints").Set("kind = ?", kind).Set("text = ?", text).
		Set("updated_at = now()").Where("id = ?", id).Where("exploration_id = ?", expID).Exec(context.Background())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("约束不存在")
	}
	return nil
}

// DeleteConstraint removes a constraint; scoped to this exploration. Returns an
// error if no such constraint exists.
func (s *taskConstraintStore) DeleteConstraint(expID, id int64) error {
	res, err := s.db.Core.NewDelete().Table("task_constraints").Where("id = ?", id).
		Where("exploration_id = ?", expID).Exec(context.Background())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("约束不存在")
	}
	return nil
}
