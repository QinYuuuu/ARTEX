package db

import "context"

// SkillStore owns the persistent part of skill management.
type SkillStore interface {
	RecentSkillCalls(context.Context, string, int) ([]SkillCall, error)
	DeleteSkillVisibility(context.Context, string) error
}
type skillStore struct{ db *DB }

// NewSkillStore borrows the initialized shared connection.
func NewSkillStore() SkillStore { return GetDB().Skills() }

func (d *DB) Skills() SkillStore {
	if d == nil {
		return nil
	}
	return &skillStore{db: d}
}

func (s *skillStore) RecentSkillCalls(ctx context.Context, name string, limit int) ([]SkillCall, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := []SkillCall{}
	err := s.db.Core.NewSelect().TableExpr("skill_usage").
		ColumnExpr("ts, COALESCE(agent_key,'') AS agent_key, COALESCE(task_id,0) AS task_id, COALESCE(session_id,'') AS session_id, args_len").
		Where("skill = ? AND found", name).OrderExpr("ts DESC").Limit(limit).Scan(ctx, &out)
	return out, err
}

func (s *skillStore) DeleteSkillVisibility(ctx context.Context, name string) error {
	_, err := s.db.Core.NewDelete().TableExpr("agent_skill_visibility").Where("skill_name = ?", name).Exec(ctx)
	return err
}
