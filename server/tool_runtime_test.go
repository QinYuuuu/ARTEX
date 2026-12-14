package server

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/require"
)

func hostToolForTest(t *testing.T, s *Server, key string) actool.CoreTool {
	t.Helper()
	tools, _ := hostTools(s.TaskCoordinator)()
	for _, tool := range tools {
		if tool.Name() == key {
			return tool
		}
	}
	t.Fatalf("host tool %q is not registered", key)
	return nil
}

// Each call must observe catalog edits without re-seeding or re-binding.
func TestHostToolAssemblyMatchesCatalog(t *testing.T) {
	pg := tests.InitTestDB(t)
	rt := &Runtime{pg: pg, assets: pg.Assets()}
	provider := hostTools(&TaskCoordinator{Runtime: rt})
	tools, deferred := provider()
	require.Empty(t, deferred)
	defaults := hosttool.Defaults()
	retests := hosttool.RetestDefaults()
	require.Len(t, tools, len(defaults)+len(retests))
	// Retests are separate from the reset catalog and precede the platform group.
	expected := slices.Insert(defaults, 14, retests...)
	for i, tool := range tools {
		require.Equal(t, expected[i].Key, tool.Name())
		require.Equal(t, expected[i].Description, tool.Description())
		schema, err := json.Marshal(tool.InputSchema())
		require.NoError(t, err)
		require.JSONEq(t, string(expected[i].Schema), string(schema))
	}
	row := &db.Tool{Key: "custom_fixture", Kind: "command", Agents: []string{"fixture"}, Enabled: true, Deferred: true}
	require.NoError(t, pg.Tools().CreateCustomTool(t.Context(), row))
	next, bindings := provider()
	require.Len(t, next, len(tools)+1)
	require.Equal(t, row.Key, next[len(tools)].Name())
	require.Equal(t, row.Agents, bindings[row.Key])
	require.NoError(t, pg.Tools().DeleteCustomTool(t.Context(), row.Key))
	again, bindings := provider()
	require.Len(t, again, len(tools))
	require.Empty(t, bindings)
}
