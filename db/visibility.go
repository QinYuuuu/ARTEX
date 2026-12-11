package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// VisibilityStore owns the two visibility relations. Each bulk replacement is
// atomic; callers control the ordering between MCP and Skill replacements.
type VisibilityStore interface {
	FindAgentID(context.Context, string) (int64, bool, error)
	AgentVisible(context.Context, int64, string) ([]int64, error)
	ResourceAgents(context.Context, string, int64) ([]int64, error)
	SetAgentVisibilityKind(context.Context, int64, string, []int64) error
	ToggleVisibility(context.Context, int64, string, int64, bool) error
	AgentSkillNames(context.Context, int64) ([]string, error)
	SkillAgents(context.Context, string) ([]int64, error)
	SetAgentSkillVisibility(context.Context, int64, []string) error
	ToggleSkillVisibility(context.Context, int64, string, bool) error
}

type visibilityStore struct{ db *DB }

var _ VisibilityStore = (*visibilityStore)(nil)

// Visibility borrows the initialized pool; it never opens or closes a connection.
// NewVisibilityStore borrows the initialized shared connection.
func NewVisibilityStore() VisibilityStore { return GetDB().Visibility() }

func (d *DB) Visibility() VisibilityStore {
	if d == nil {
		return nil
	}
	return &visibilityStore{db: d}
}

func (s *visibilityStore) FindAgentID(ctx context.Context, key string) (int64, bool, error) {
	if err := visibilityTextError(key); err != nil {
		return 0, false, err
	}
	var id int64
	err := s.db.Core.NewSelect().Table("agents").Column("id").Where("key = ?", key).Scan(ctx, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

func (s *visibilityStore) AgentVisible(ctx context.Context, agentID int64, kind string) ([]int64, error) {
	if err := visibilityTextError(kind); err != nil {
		return nil, err
	}
	var out []int64
	err := s.db.Core.NewSelect().Table("agent_visibility").Column("resource_id").
		Where("agent_id = ? AND resource_kind = ? AND enabled", agentID, kind).Scan(ctx, &out)
	return out, err
}

func (s *visibilityStore) ResourceAgents(ctx context.Context, kind string, id int64) ([]int64, error) {
	if err := visibilityTextError(kind); err != nil {
		return nil, err
	}
	var out []int64
	err := s.db.Core.NewSelect().Table("agent_visibility").Column("agent_id").
		Where("resource_kind = ? AND resource_id = ? AND enabled", kind, id).Scan(ctx, &out)
	return out, err
}

func (s *visibilityStore) SetAgentVisibilityKind(ctx context.Context, agentID int64, kind string, ids []int64) error {
	if err := visibilityTextError(kind); err != nil {
		return err
	}
	return s.db.RunInTx(ctx, func(ctx context.Context, op Operator) error {
		if _, err := op.Core.NewDelete().Table("agent_visibility").Where("agent_id = ? AND resource_kind = ?", agentID, kind).Exec(ctx); err != nil {
			return err
		}
		for _, id := range ids {
			if err := insertVisibility(ctx, op, agentID, kind, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func insertVisibility(ctx context.Context, op Operator, agentID int64, kind string, id int64) error {
	values := map[string]any{"agent_id": agentID, "resource_kind": kind, "resource_id": id, "enabled": true}
	_, err := op.Core.NewInsert().Model(&values).Table("agent_visibility").
		On("CONFLICT (agent_id, resource_kind, resource_id, mcp_tool_name) DO UPDATE").Set("enabled = true").Exec(ctx)
	return err
}

func (s *visibilityStore) ToggleVisibility(ctx context.Context, agentID int64, kind string, id int64, on bool) error {
	if err := visibilityTextError(kind); err != nil {
		return err
	}
	if on {
		return insertVisibility(ctx, s.db.Operator, agentID, kind, id)
	}
	_, err := s.db.Core.NewDelete().Table("agent_visibility").
		Where("agent_id = ? AND resource_kind = ? AND resource_id = ?", agentID, kind, id).Exec(ctx)
	return err
}

func (s *visibilityStore) AgentSkillNames(ctx context.Context, agentID int64) ([]string, error) {
	var out []string
	err := s.db.Core.NewSelect().Table("agent_skill_visibility").Column("skill_name").
		Where("agent_id = ? AND enabled", agentID).OrderExpr("skill_name").Scan(ctx, &out)
	return out, err
}

func (s *visibilityStore) SkillAgents(ctx context.Context, name string) ([]int64, error) {
	if err := visibilityTextError(name); err != nil {
		return nil, err
	}
	var out []int64
	err := s.db.Core.NewSelect().Table("agent_skill_visibility").Column("agent_id").
		Where("skill_name = ? AND enabled", name).Scan(ctx, &out)
	return out, err
}

func (s *visibilityStore) SetAgentSkillVisibility(ctx context.Context, agentID int64, names []string) error {
	return s.db.RunInTx(ctx, func(ctx context.Context, op Operator) error {
		if _, err := op.Core.NewDelete().Table("agent_skill_visibility").Where("agent_id = ?", agentID).Exec(ctx); err != nil {
			return err
		}
		for _, name := range names {
			if err := visibilityTextError(name); err != nil {
				return err
			}
			if err := insertSkillVisibility(ctx, op, agentID, name); err != nil {
				return err
			}
		}
		return nil
	})
}

func insertSkillVisibility(ctx context.Context, op Operator, agentID int64, name string) error {
	values := map[string]any{"agent_id": agentID, "skill_name": name, "enabled": true}
	_, err := op.Core.NewInsert().Model(&values).Table("agent_skill_visibility").
		On("CONFLICT (agent_id, skill_name) DO UPDATE").Set("enabled = true").Exec(ctx)
	return err
}

func (s *visibilityStore) ToggleSkillVisibility(ctx context.Context, agentID int64, name string, on bool) error {
	if err := visibilityTextError(name); err != nil {
		return err
	}
	if on {
		return insertSkillVisibility(ctx, s.db.Operator, agentID, name)
	}
	_, err := s.db.Core.NewDelete().Table("agent_skill_visibility").Where("agent_id = ? AND skill_name = ?", agentID, name).Exec(ctx)
	return err
}

// Bun's literal formatter removes NUL bytes; retain PostgreSQL's previous text
// rejection instead of accidentally addressing a different key or Skill.
func visibilityTextError(value string) error {
	if strings.IndexByte(value, 0) >= 0 {
		return &pgconn.PgError{Severity: "ERROR", Code: "22021", Message: "invalid byte sequence for encoding \"UTF8\": 0x00"}
	}
	return nil
}

// Legacy runtime callers share this implementation until their slices migrate.
func (d *DB) AgentVisible(id int64, kind string) ([]int64, error) {
	return d.Visibility().AgentVisible(context.Background(), id, kind)
}

func (d *DB) ResourceAgents(kind string, id int64) ([]int64, error) {
	return d.Visibility().ResourceAgents(context.Background(), kind, id)
}

func (d *DB) SetAgentVisibilityKind(id int64, kind string, ids []int64) error {
	return d.Visibility().SetAgentVisibilityKind(context.Background(), id, kind, ids)
}

func (d *DB) ToggleVisibility(agentID int64, kind string, id int64, on bool) error {
	return d.Visibility().ToggleVisibility(context.Background(), agentID, kind, id, on)
}

func (d *DB) AgentSkillNames(id int64) ([]string, error) {
	return d.Visibility().AgentSkillNames(context.Background(), id)
}

func (d *DB) SkillAgents(name string) ([]int64, error) {
	return d.Visibility().SkillAgents(context.Background(), name)
}

func (d *DB) SetAgentSkillVisibility(id int64, names []string) error {
	return d.Visibility().SetAgentSkillVisibility(context.Background(), id, names)
}

func (d *DB) ToggleSkillVisibility(id int64, name string, on bool) error {
	return d.Visibility().ToggleSkillVisibility(context.Background(), id, name, on)
}
