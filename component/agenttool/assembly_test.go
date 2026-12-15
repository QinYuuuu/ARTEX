package agenttool

import (
	"context"
	"errors"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	mcpruntime "github.com/Autumn-27/artex/internal/runtime/mcp"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestToolAssemblerReadsCurrentCatalog(t *testing.T) {
	t.Parallel()
	catalog := mockdb.NewMockToolStore(t)
	agents := mockdb.NewMockAgentStore(t)
	agents.EXPECT().GetAgentByKey("fixture").Return(nil, nil).Maybe()
	assembler := &toolAssembler{catalog: catalog, agents: agents}
	tool := actool.Build(actool.Spec{Name: "example", Description: "original"})
	base := []actool.CoreTool{tool}
	row := &db.Tool{Key: tool.Name(), Enabled: true, Agents: []string{"fixture"}, Description: "override"}
	catalog.EXPECT().ListTools(mock.Anything).Return([]*db.Tool{row}, nil).Once()
	out := assembler.Resolve(t.Context(), "fixture", base)
	require.Len(t, out, 1)
	require.Equal(t, "override", out[0].Description())
	require.Equal(t, "original", base[0].Description())

	catalog.EXPECT().ListTools(mock.Anything).Return([]*db.Tool{{Key: tool.Name(), Enabled: false}}, nil).Once()
	require.Empty(t, assembler.Resolve(t.Context(), "fixture", base))

	catalog.EXPECT().ListTools(mock.Anything).Return(nil, errors.New("unavailable")).Once()
	require.Equal(t, base, assembler.Resolve(t.Context(), "fixture", base))
}

func TestAugmentUsesRunScopedSessionAndVisibleTools(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	agents := mockdb.NewMockAgentStore(t)
	visibility := mockdb.NewMockVisibilityStore(t)
	servers := mockdb.NewMockMCPStore(t)
	skills := mockcomponent.NewMockSkillSync(t)
	agents.EXPECT().GetAgentByKey("fixture").Return(&db.Agent{ID: 7, Key: "fixture"}, nil).Twice()
	visibility.EXPECT().AgentSkillNames(ctx, int64(7)).Return(nil, nil).Twice()
	visibility.EXPECT().AgentVisible(ctx, int64(7), "mcp").Return([]int64{1, 2}, nil).Twice()
	visible := &db.MCPServer{ID: 1, Name: "visible", Enabled: true}
	servers.EXPECT().List(mock.Anything).Return([]*db.MCPServer{
		visible, {ID: 2, Name: "disabled"}, {ID: 3, Name: "unbound", Enabled: true},
	}, nil).Twice()
	skills.EXPECT().Root().Return(t.TempDir()).Twice()

	var closed [2]bool
	opened := 0
	h := &toolAssembler{
		agents: agents, visibility: visibility, mcps: servers, skillSync: skills,
		openMCP: func(got context.Context, selected []dto.MCPServer) ([]mcpruntime.ServerTools, func()) {
			require.Equal(t, ctx, got)
			require.Equal(t, []dto.MCPServer{dto.MCPServer(*visible)}, selected)
			run := opened
			opened++
			tool := actool.Build(actool.Spec{Name: "remote"})
			return []mcpruntime.ServerTools{{ID: 1, Name: "visible", Tools: []actool.CoreTool{tool}}}, func() { closed[run] = true }
		},
		hostTools: func() ([]actool.CoreTool, map[string][]string) {
			return []actool.CoreTool{actool.Build(actool.Spec{Name: "local"})}, map[string][]string{
				"local": {"fixture"}, "other": {"different"},
			}
		},
	}
	tools, first, closeFirst := h.Augment(ctx, "fixture")
	require.Len(t, tools, 2)
	require.Equal(t, []string{"remote", "local"}, first.Deferred)
	require.Equal(t, first.Deferred, first.GlobalNames)
	require.True(t, first.Unlock.Has("local"))
	_, second, closeSecond := h.Augment(ctx, "fixture")
	require.NotSame(t, first.Unlock, second.Unlock)
	require.Equal(t, [2]bool{}, closed)
	closeSecond()
	require.Equal(t, [2]bool{false, true}, closed)
	closeFirst()
	require.Equal(t, [2]bool{true, true}, closed)
}
