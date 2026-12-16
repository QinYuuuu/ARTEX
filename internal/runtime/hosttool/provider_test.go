package hosttool

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/stretchr/testify/require"
)

func TestProviderReloadsCustomToolsAndKeepsBuiltinsOnError(t *testing.T) {
	t.Parallel()
	store := mockdb.NewMockToolStore(t)
	p := &Provider{platform: Platform{Catalog: store}}
	store.EXPECT().ListCustomTools().Return([]*db.Tool{
		{Key: "fixture", Enabled: true, Deferred: true, Agents: []string{"demo"}},
	}, nil).Once()
	tools, deferred := p.Tools()
	require.NotEmpty(t, tools)
	require.Equal(t, "fixture", tools[len(tools)-1].Name())
	require.Equal(t, map[string][]string{"fixture": {"demo"}}, deferred)

	store.EXPECT().ListCustomTools().Return(nil, errors.New("catalog unavailable")).Once()
	builtins, deferred := p.Tools()
	require.Empty(t, deferred)
	require.NotEmpty(t, builtins)
	require.Len(t, builtins, len(tools)-1)
	for i, tool := range builtins {
		require.Equal(t, tools[i].Name(), tool.Name())
	}
}

func TestNewProviderDefersExecutionLookupUntilInvocation(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name(), SkillDir: t.TempDir()}
	_, err := NewProvider(cfg, Resources{})
	require.ErrorContains(t, err, "task engine")
	engine := &toolEngine{index: &taskstate.Index{}}
	p, err := NewProvider(cfg, Resources{Context: t.Context(), Engine: engine})
	require.NoError(t, err)
	require.Same(t, engine, p.tasks.runtime)
	result, err := p.tasks.toolSpawnTask().Call(t.Context(), nil, nil)
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Contains(t, result.Flatten(), "task runtime is not initialized")
}
