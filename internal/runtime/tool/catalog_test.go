package tool

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

type unusedTester struct{}

func (unusedTester) Test(context.Context, dto.ToolTestInput) dto.ToolTestResult {
	panic("catalog access must not execute a tool")
}

func TestCatalogPreservesPriorityAndCopiesMutableFields(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	defaults := []dto.ToolDefaults{
		{Key: "first", Description: "builtin", Schema: []byte("{}"), Agents: []string{"one"}},
		{Key: "first", Description: "host"},
		{Key: "empty", Agents: []string{}},
		{Key: "nil"},
	}
	release, err := Bind(cfg, defaults, unusedTester{})
	require.NoError(t, err)
	t.Cleanup(release)
	defaults[0].Schema[0] = 'x'
	defaults[0].Agents[0] = "changed"
	copyCfg := *cfg
	for range 2 {
		catalog, _, err := Lookup(&copyCfg)
		require.NoError(t, err)
		d, ok := catalog.Defaults("first")
		require.True(t, ok)
		require.Equal(t, "builtin", d.Description)
		require.Equal(t, "{}", string(d.Schema))
		require.Equal(t, []string{"one"}, d.Agents)
		d.Schema[0] = 'x'
		d.Agents[0] = "changed"
		d, _ = catalog.Defaults("empty")
		require.Equal(t, []string{}, d.Agents)
		d, _ = catalog.Defaults("nil")
		require.Nil(t, d.Agents)
		_, ok = catalog.Defaults("unknown")
		require.False(t, ok)
	}
}

func TestCatalogIdentityAndRelease(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	for _, bad := range []*config.Config{nil, {}} {
		_, err := Bind(bad, nil, unusedTester{})
		require.Error(t, err)
		_, _, err = Lookup(bad)
		require.Error(t, err)
	}
	_, err := Bind(cfg, nil, nil)
	require.Error(t, err)
	release, err := Bind(cfg, nil, unusedTester{})
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = Bind(cfg, nil, unusedTester{})
	require.ErrorContains(t, err, "already registered")
	release()
	_, _, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	replacement, err := Bind(cfg, nil, unusedTester{})
	require.NoError(t, err)
	t.Cleanup(replacement)
	release()
	_, _, err = Lookup(cfg)
	require.NoError(t, err)
}
