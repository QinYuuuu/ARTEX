package db

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestToolStoreCatalogCompatibility(t *testing.T) {
	d, _ := initTestDB(t)
	store := d.Tools()
	ctx := t.Context()
	key := "catalog_test_custom"
	require.NoError(t, store.CreateCustomTool(ctx, &Tool{Key: key, Kind: "shell", Enabled: true, Deferred: true}))
	item, err := store.GetTool(ctx, key)
	require.NoError(t, err)
	require.NotNil(t, item)
	require.JSONEq(t, `{}`, string(item.Schema))
	require.JSONEq(t, `{}`, string(item.Exec))
	require.Equal(t, []string{}, item.Agents)
	require.False(t, item.System)
	require.True(t, item.Deferred)
	var agents string
	require.NoError(t, d.QueryRow(`SELECT agents::text FROM tools WHERE key=$1`, key).Scan(&agents))
	require.Equal(t, "null", agents, "nil bindings retain the existing JSON storage format")
	require.Error(t, store.CreateCustomTool(ctx, &Tool{Key: key, Kind: "shell"}), "duplicate keys remain constrained by PostgreSQL")
	item.Description = "edited"
	item.Agents = []string{"worker"}
	item.Deferred = false
	require.NoError(t, store.UpdateCustomTool(ctx, item))
	got, err := d.GetTool(key)
	require.NoError(t, err)
	require.Equal(t, "edited", got.Description)
	require.Equal(t, []string{"worker"}, got.Agents)
	require.NoError(t, store.UpdateTool(ctx, key, "page edited", nil, nil, false))
	got, err = store.GetTool(ctx, key)
	require.NoError(t, err)
	require.False(t, got.Enabled)
	require.Equal(t, []string{}, got.Agents)
	// Reset changes only the existing reset fields; it does not change a custom row's kind/system/exec.
	require.NoError(t, store.UpsertToolForce(ctx, key, "defaults", nil, nil))
	got, err = store.GetTool(ctx, key)
	require.NoError(t, err)
	require.False(t, got.System)
	require.Equal(t, "shell", got.Kind)
	require.True(t, got.Enabled)
	builtin := "catalog_test_builtin"
	require.NoError(t, store.UpsertToolForce(ctx, builtin, "builtin defaults", nil, json.RawMessage(`["worker"]`)))
	require.NoError(t, store.UpdateCustomTool(ctx, &Tool{Key: builtin, Description: "must not replace", Kind: "shell"}))
	require.NoError(t, store.DeleteCustomTool(ctx, builtin))
	got, err = store.GetTool(ctx, builtin)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.True(t, got.System)
	require.Equal(t, "builtin defaults", got.Description)
	items, err := store.ListTools(ctx)
	require.NoError(t, err)
	for i := 1; i < len(items); i++ {
		require.Less(t, items[i-1].Key, items[i].Key)
	}
	require.NoError(t, d.DeleteCustomTool(key))
	got, err = store.GetTool(ctx, key)
	require.NoError(t, err)
	require.Nil(t, got)
	require.NoError(t, store.SetSetting("python_interpreter", "/example/python"))
	value, ok, err := d.GetSetting("python_interpreter")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "/example/python", value)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = store.GetTool(canceled, builtin)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, store.UpdateTool(canceled, builtin, "no update", nil, nil, false), context.Canceled)
}
