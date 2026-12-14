package db

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

// SkillStore owns the persistent part of skill management.
type SkillStore interface {
	RecentSkillCalls(context.Context, string, int) ([]SkillCall, error)
	DeleteSkillVisibility(context.Context, string) error
}
type skillStore struct{ db *DB }

// NewSkillStore borrows the initialized shared connection.
func NewSkillStore() SkillStore { return NewSkillStoreWithDB(GetDB()) }

func NewSkillStoreWithDB(d *DB) SkillStore {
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

// SkillUsage is one Skill() invocation — the always-on skill call ledger. Written
// by the metering wrapper before each call, including unknown skill names.
// Carries only dimensions (which skill, which agent, which task/session), never the
// caller's args text — args_len is kept so an "empty vs substantial context" split
// is still possible without storing prompt content, mirroring llm_usage.
//
// Rows deliberately outlive their task: skill_usage has no foreign keys, so deleting
// a task keeps its skill statistics intact (same rationale as llm_usage).
type SkillUsage struct {
	Skill         string `json:"skill"`          // skill directory name (matches agent_skill_visibility.skill_name)
	AgentKey      string `json:"agent_key"`      // worker / planner / mainagent / custom agent key
	TaskID        int64  `json:"task_id"`        // 0 for non-task runs (chat sessions)
	ExplorationID int64  `json:"exploration_id"` // 0 when unknown
	IntentID      int64  `json:"intent_id"`      // worker's intent node; 0 for planner/mainagent/chat
	SessionID     string `json:"session_id"`     // chat conversation id; empty for task runs
	ArgsLen       int    `json:"args_len"`
	Found         bool   `json:"found"` // false = the model named a skill that does not exist
}

// InsertSkillUsage appends one ledger row. Best-effort: callers log and continue on
// error (a lost metering row must never break a skill invocation).
func (s *usageStore) InsertSkillUsage(u *SkillUsage) error {
	values := map[string]any{
		"skill":          u.Skill,
		"args_len":       u.ArgsLen,
		"found":          u.Found,
		"agent_key":      nullIfEmpty(u.AgentKey),
		"session_id":     nullIfEmpty(u.SessionID),
		"task_id":        nullIfZero(u.TaskID),
		"exploration_id": nullIfZero(u.ExplorationID),
		"intent_id":      nullIfZero(u.IntentID),
	}
	_, err := s.db.Core.NewInsert().Model(&values).Table("skill_usage").Exec(context.Background())
	return err
}

func nullIfZero(v int64) any {
	if v > 0 {
		return v
	}
	return nil
}

// SkillStat is one skill's aggregate usage, for the skills page.
type SkillStat = dto.SkillStat

// SkillStats aggregates the whole ledger grouped by skill, most-used first. Skills
// that were never invoked are absent — callers merge against the skill list on disk.
// Only resolved calls count; misses are reported separately by MissingSkillStats.
func (d *statisticsStoreImpl) SkillStats() ([]SkillStat, error) {
	return d.skillStats(true)
}

// MissingSkillStats keeps unknown skill names separate from resolved calls.
func (d *statisticsStoreImpl) MissingSkillStats() ([]SkillStat, error) {
	return d.skillStats(false)
}

func skillUsageByName(core bun.IDB, found bool) *bun.SelectQuery {
	return core.NewSelect().Table("skill_usage").Column("skill").
		ColumnExpr("COUNT(*) AS calls, MAX(ts) AS last_used").
		Where("found = ?", found).Group("skill").Order("calls DESC", "skill")
}

func (d *statisticsStoreImpl) skillStats(found bool) ([]SkillStat, error) {
	if d.db == nil || d.db.Core == nil {
		return nil, ErrDBUninitialized
	}
	q := skillUsageByName(d.db.Core, found).
		ColumnExpr("COALESCE(jsonb_agg(DISTINCT agent_key ORDER BY agent_key) FILTER (WHERE agent_key IS NOT NULL), '[]'::jsonb) AS agents")
	if found {
		q.ColumnExpr("COUNT(DISTINCT task_id) AS tasks")
	}
	out := []SkillStat{}
	if err := q.Scan(context.Background(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SkillCall is one row of a skill's recent-call list (detail panel).
type SkillCall struct {
	TS        time.Time `json:"ts"`
	AgentKey  string    `json:"agent_key"`
	TaskID    int64     `json:"task_id"`
	SessionID string    `json:"session_id"`
	ArgsLen   int       `json:"args_len"`
}

// RecentSkillCalls returns the most recent invocations of one skill, newest first.
func (d *DB) RecentSkillCalls(skill string, limit int) ([]SkillCall, error) {
	return NewSkillStoreWithDB(d).RecentSkillCalls(context.Background(), skill, limit)
}

// SkillCallsByTask counts a task's skill loads, most-used first. Powers a per-task
// view of which procedures its agents actually reached for.
func (d *DB) SkillCallsByTask(taskID int64) ([]SkillStat, error) {
	out := []SkillStat{}
	err := skillUsageByName(d.Core, true).Where("task_id = ?", taskID).
		ColumnExpr("'[]'::jsonb AS agents").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteSkillVisibility removes visibility rows when a Skill is deleted.
func (d *DB) DeleteSkillVisibility(skillName string) error {
	return NewSkillStoreWithDB(d).DeleteSkillVisibility(context.Background(), skillName)
}
