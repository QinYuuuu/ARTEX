package visibility

import (
	"errors"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestReadShapesAndStringIDs(t *testing.T) {
	store := mocks.NewMockVisibilityStore(t)
	s := &service{store: store}
	ctx := t.Context()
	store.EXPECT().ResourceAgents(ctx, "mcp", int64(9)).Return([]int64{9007199254740993}, nil).Once()
	out, err := s.MCP(ctx, 9)
	require.NoError(t, err)
	require.Equal(t, []string{"9007199254740993"}, out)
	store.EXPECT().SkillAgents(ctx, "123").Return(nil, nil).Once()
	out, err = s.Skill(ctx, "123")
	require.NoError(t, err)
	require.Equal(t, []string{}, out)
	store.EXPECT().ResourceAgents(ctx, "mcp", int64(0)).Return(nil, nil).Once()
	out, err = s.MCP(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, []string{}, out)
	failure := errors.New("read failed")
	store.EXPECT().AgentVisible(ctx, int64(7), "mcp").Return(nil, failure).Once()
	store.EXPECT().AgentSkillNames(ctx, int64(7)).Return(nil, failure).Once()
	agent, err := s.Agent(ctx, 7)
	require.NoError(t, err)
	require.Nil(t, agent.MCP)
	require.Equal(t, []string{}, agent.Skill)
	store.EXPECT().SkillAgents(ctx, "demo").Return(nil, failure).Once()
	_, err = s.Skill(ctx, "demo")
	require.ErrorIs(t, err, failure)
	store.EXPECT().ResourceAgents(ctx, "mcp", int64(9)).Return(nil, failure).Once()
	_, err = s.MCP(ctx, 9)
	require.ErrorIs(t, err, failure)
}

func TestAgentLookupAndOrderedReplacement(t *testing.T) {
	for _, stage := range []string{"mcp failure", "skill failure", "success"} {
		t.Run(stage, func(t *testing.T) {
			store := mocks.NewMockVisibilityStore(t)
			s := &service{store: store}
			failure := errors.New("write failed")
			var firstErr, secondErr error
			if stage == "mcp failure" {
				firstErr = failure
			}
			if stage == "skill failure" {
				secondErr = failure
			}
			first := store.EXPECT().SetAgentVisibilityKind(mock.Anything, int64(7), "mcp", []int64{9}).Return(firstErr).Once()
			if firstErr == nil {
				store.EXPECT().SetAgentSkillVisibility(mock.Anything, int64(7), []string{"demo"}).Return(secondErr).NotBefore(first).Once()
			}
			err := s.SetAgent(t.Context(), 7, dto.AgentVisibility{MCP: []int64{9}, Skill: []string{"demo"}})
			if stage == "success" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, failure)
			}
		})
	}
	store := mocks.NewMockVisibilityStore(t)
	s := &service{store: store}
	store.EXPECT().FindAgentID(mock.Anything, "planner").Return(int64(7), true, nil).Once()
	id, err := s.PrepareAgent(t.Context(), "planner")
	require.NoError(t, err)
	require.Equal(t, int64(7), id)
	store.EXPECT().FindAgentID(mock.Anything, "missing").Return(int64(0), false, nil).Once()
	_, err = s.PrepareAgent(t.Context(), "missing")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.NotFound, app.Kind)
	failure := errors.New("lookup failed")
	store.EXPECT().FindAgentID(mock.Anything, "bad").Return(int64(0), false, failure).Once()
	_, err = s.PrepareAgent(t.Context(), "bad")
	require.ErrorIs(t, err, failure)
}

func TestExplicitVisibilityStatesAndWriteErrors(t *testing.T) {
	store := mocks.NewMockVisibilityStore(t)
	s := &service{store: store}
	for _, on := range []bool{true, false} {
		store.EXPECT().ToggleVisibility(mock.Anything, int64(7), "mcp", int64(9), on).Return(nil).Once()
		require.NoError(t, s.SetMCP(t.Context(), dto.MCPVisibilityChange{AgentID: 7, ResourceID: 9, Visible: on}))
		store.EXPECT().ToggleSkillVisibility(mock.Anything, int64(7), "123", on).Return(nil).Once()
		require.NoError(t, s.SetSkill(t.Context(), dto.SkillVisibilityChange{AgentID: 7, SkillName: "123", Visible: on}))
	}
	failure := errors.New("write failed")
	store.EXPECT().ToggleVisibility(mock.Anything, int64(0), "mcp", int64(0), false).Return(failure).Once()
	require.ErrorIs(t, s.SetMCP(t.Context(), dto.MCPVisibilityChange{}), failure)
	store.EXPECT().ToggleSkillVisibility(mock.Anything, int64(0), "", false).Return(failure).Once()
	require.ErrorIs(t, s.SetSkill(t.Context(), dto.SkillVisibilityChange{}), failure)
}

func TestUnavailable(t *testing.T) {
	s := &service{}
	ctx := t.Context()
	_, prepareErr := s.PrepareAgent(ctx, "planner")
	_, agentErr := s.Agent(ctx, 7)
	_, mcpErr := s.MCP(ctx, 9)
	_, skillErr := s.Skill(ctx, "demo")
	for _, err := range []error{s.Ready(ctx), prepareErr, agentErr, mcpErr, skillErr,
		s.SetAgent(ctx, 7, dto.AgentVisibility{}), s.SetMCP(ctx, dto.MCPVisibilityChange{}), s.SetSkill(ctx, dto.SkillVisibilityChange{})} {
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Unavailable, app.Kind)
	}
}
