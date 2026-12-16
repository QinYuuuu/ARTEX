package hosttool

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestProviderReloadsCustomToolsAndKeepsBuiltinsOnError(t *testing.T) {
	t.Parallel()
	store := mockdb.NewMockToolStore(t)
	p := &Provider{Platform: Platform{Catalog: store}}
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
