// Package visibility owns Agent-resource visibility use cases.
package visibility

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

type service struct{ store db.VisibilityStore }

var _ component.Visibility = (*service)(nil)

func New(cfg *config.Config) (component.Visibility, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{store: pg.Visibility()}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func (s *service) PrepareAgent(ctx context.Context, key string) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	id, found, err := s.store.FindAgentID(ctx, key)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, apperrors.New(apperrors.NotFound, "agent not found")
	}
	return id, nil
}

func (s *service) Agent(ctx context.Context, id int64) (dto.AgentVisibility, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AgentVisibility{}, err
	}
	// Retain the existing best-effort reads and distinct empty-array shapes.
	mcp, _ := s.store.AgentVisible(ctx, id, "mcp")
	skills, _ := s.store.AgentSkillNames(ctx, id)
	if skills == nil {
		skills = []string{}
	}
	return dto.AgentVisibility{MCP: mcp, Skill: skills}, nil
}

func (s *service) SetAgent(ctx context.Context, id int64, in dto.AgentVisibility) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	// Each replacement is atomic; the two replacements intentionally commit in
	// order, preserving MCP changes if the later Skill replacement fails.
	if err := s.store.SetAgentVisibilityKind(ctx, id, "mcp", in.MCP); err != nil {
		return err
	}
	return s.store.SetAgentSkillVisibility(ctx, id, in.Skill)
}

func agentIDs(ids []int64) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strconv.FormatInt(id, 10))
	}
	return out
}

func (s *service) MCP(ctx context.Context, id int64) ([]string, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	ids, err := s.store.ResourceAgents(ctx, "mcp", id)
	if err != nil {
		return nil, err
	}
	return agentIDs(ids), nil
}

func (s *service) SetMCP(ctx context.Context, in dto.MCPVisibilityChange) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.store.ToggleVisibility(ctx, in.AgentID, "mcp", in.ResourceID, in.Visible)
}

func (s *service) Skill(ctx context.Context, name string) ([]string, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	ids, err := s.store.SkillAgents(ctx, name)
	if err != nil {
		return nil, err
	}
	return agentIDs(ids), nil
}

func (s *service) SetSkill(ctx context.Context, in dto.SkillVisibilityChange) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	// Visibility remains editable for Git-managed Skills; no file mutation occurs.
	return s.store.ToggleSkillVisibility(ctx, in.AgentID, in.SkillName, in.Visible)
}
