package hosttool

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestCatalogIsDetachedFromRuntime(t *testing.T) {
	defaults := Defaults()
	require.Len(t, defaults, 24)
	seen := map[string]bool{}
	for _, d := range defaults {
		require.False(t, seen[d.Key], d.Key)
		seen[d.Key] = true
		require.Equal(t, []string{"auto"}, d.Agents)
		require.NotEmpty(t, d.Schema)
	}
	retests := RetestDefaults()
	require.Len(t, retests, 2)
	for _, d := range retests {
		require.False(t, seen[d.Key])
		require.Equal(t, []string{db.FindingRetestAgentKey}, d.Agents)
	}
	catalog := Catalog()
	require.Equal(t, defaults, catalog[len(catalog)-len(defaults):])
	defaults[0].Schema[0] = '!'
	defaults[0].Agents[0] = "changed"
	require.Equal(t, catalog, Catalog())
}

func TestCustomToolsUseOneSnapshotPerRun(t *testing.T) {
	store := mockdb.NewMockToolStore(t)
	rows := []*db.Tool{
		{Key: "environment", Kind: "shell", Enabled: true},
		{Key: "example", Kind: "command", Enabled: true, Deferred: true, Agents: []string{"example-agent"}},
		{Key: "disabled", Kind: "command", Deferred: true},
	}
	store.EXPECT().ListCustomTools().Return(rows, nil).Once()
	runner := CustomRunner{}
	tools, bindings, err := runner.Tools(store)
	require.NoError(t, err)
	require.Len(t, tools, 2)
	require.Equal(t, "example", tools[0].Name())
	require.Equal(t, "disabled", tools[1].Name())
	require.Equal(t, map[string][]string{"example": {"example-agent"}}, bindings)
	unavailable := errors.New("catalog unavailable")
	store.EXPECT().ListCustomTools().Return(nil, unavailable).Once()
	tools, bindings, err = runner.Tools(store)
	require.ErrorIs(t, err, unavailable)
	require.Nil(t, tools)
	require.Nil(t, bindings)
}
