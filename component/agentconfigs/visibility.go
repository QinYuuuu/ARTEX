package agentconfigs

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) PrepareAgentVisibility(ctx context.Context, key string) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	id, found, err := s.visibility.FindAgentID(ctx, key)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, apperrors.New(apperrors.NotFound, "agent not found")
	}
	return id, nil
}

func (s *service) AgentVisibility(ctx context.Context, id int64) (dto.AgentVisibility, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AgentVisibility{}, err
	}
	// Retain the existing best-effort reads and distinct empty-array shapes.
	mcp, _ := s.visibility.AgentVisible(ctx, id, "mcp")
	skills, _ := s.visibility.AgentSkillNames(ctx, id)
	if skills == nil {
		skills = []string{}
	}
	return dto.AgentVisibility{MCP: mcp, Skill: skills}, nil
}

func (s *service) SetAgentVisibility(ctx context.Context, id int64, in dto.AgentVisibility) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	// Each replacement is atomic; the two replacements intentionally commit in
	// order, preserving MCP changes if the later Skill replacement fails.
	if err := s.visibility.SetAgentVisibilityKind(ctx, id, "mcp", in.MCP); err != nil {
		return err
	}
	return s.visibility.SetAgentSkillVisibility(ctx, id, in.Skill)
}

func agentIDs(ids []int64) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strconv.FormatInt(id, 10))
	}
	return out
}

func (s *service) MCPVisibility(ctx context.Context, id int64) ([]string, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	ids, err := s.visibility.ResourceAgents(ctx, "mcp", id)
	if err != nil {
		return nil, err
	}
	return agentIDs(ids), nil
}

func (s *service) SetMCPVisibility(ctx context.Context, in dto.MCPVisibilityChange) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.visibility.ToggleVisibility(ctx, in.AgentID, "mcp", in.ResourceID, in.Visible)
}

func (s *service) SkillVisibility(ctx context.Context, name string) ([]string, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	ids, err := s.visibility.SkillAgents(ctx, name)
	if err != nil {
		return nil, err
	}
	return agentIDs(ids), nil
}

func (s *service) SetSkillVisibility(ctx context.Context, in dto.SkillVisibilityChange) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	// Visibility remains editable for Git-managed Skills; no file mutation occurs.
	return s.visibility.ToggleSkillVisibility(ctx, in.AgentID, in.SkillName, in.Visible)
}
