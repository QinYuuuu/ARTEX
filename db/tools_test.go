package db

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestToolStoreCatalogCompatibility(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewToolStoreWithDB(d)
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
	require.NoError(t, d.BunDB.DB.QueryRow(`SELECT agents::text FROM tools WHERE key=$1`, key).Scan(&agents))
	require.Equal(t, "null", agents, "nil bindings retain the existing JSON storage format")
	require.Error(t, store.CreateCustomTool(ctx, &Tool{Key: key, Kind: "shell"}), "duplicate keys remain constrained by PostgreSQL")
	item.Description = "edited"
	item.Agents = []string{"worker"}
	item.Deferred = false
	require.NoError(t, store.UpdateCustomTool(ctx, item))
	got, err := store.GetTool(ctx, key)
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
	require.NoError(t, store.DeleteCustomTool(ctx, key))
	got, err = store.GetTool(ctx, key)
	require.NoError(t, err)
	require.Nil(t, got)
	settings := NewSettingsStoreWithDB(d)
	require.NoError(t, settings.SetSetting("python_interpreter", "/example/python"))
	value, ok, err := settings.GetSetting("python_interpreter")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "/example/python", value)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = store.GetTool(canceled, builtin)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, store.UpdateTool(canceled, builtin, "no update", nil, nil, false), context.Canceled)
}

func TestToolStoreConditionalMigrations(t *testing.T) {
	d, _ := initTestDB(t)
	store, ctx := NewToolStoreWithDB(d), t.Context()
	const key = "conditional_migration"
	original := json.RawMessage(`{"type":"object","properties":{"existing":{"type":"string","description":"user text"}},"required":["existing"]}`)
	require.NoError(t, NewToolSeedStoreWithDB(d).SeedTool(key, "original", original, json.RawMessage(`["worker"]`)))
	require.NoError(t, store.UpdateTool(ctx, key, "original", original, json.RawMessage(`["worker"]`), false))
	require.NoError(t, store.UpdateSystemToolDescriptionIfMatch(ctx, key, "original", "new default"))
	require.NoError(t, store.UpdateSystemToolDescriptionIfMatch(ctx, key, "original", "must not overwrite"))
	row, err := store.GetTool(ctx, key)
	require.NoError(t, err)
	require.Equal(t, "new default", row.Description)
	require.False(t, row.Enabled)

	property := json.RawMessage(`{"type":"integer"}`)
	require.NoError(t, store.AddSystemToolSchemaProperty(ctx, key, "optional", property))
	require.NoError(t, store.AddSystemToolSchemaProperty(ctx, key, "existing", property))
	row, err = store.GetTool(ctx, key)
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"object","properties":{"existing":{"type":"string","description":"user text"},"optional":{"type":"integer"}},"required":["existing"]}`, string(row.Schema))
	updated, err := store.UpdateSystemToolSchemaIfMatch(ctx, key, original, json.RawMessage(`{}`))
	require.NoError(t, err)
	require.False(t, updated, "a stale read must not overwrite a concurrent edit")
	updated, err = store.UpdateSystemToolSchemaIfMatch(ctx, key, row.Schema, original)
	require.NoError(t, err)
	require.True(t, updated)

	for _, tc := range []struct {
		name, bindings string
		want           []string
	}{
		{"original", `["worker"]`, []string{"reader"}},
		{"reordered", `["planner","worker"]`, []string{"reader"}},
		{"custom", `["custom"]`, []string{"custom"}},
		{"extra", `["worker","planner","custom"]`, []string{"worker", "planner", "custom"}},
		{"unbound", `[]`, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, store.UpdateTool(ctx, key, "user description", original, json.RawMessage(tc.bindings), false))
			require.NoError(t, store.ReplaceSystemToolBindings(ctx, key, [][]string{{"worker"}, {"worker", "planner"}}, []string{"reader"}))
			row, err := store.GetTool(ctx, key)
			require.NoError(t, err)
			require.Equal(t, tc.want, row.Agents)
			require.Equal(t, "user description", row.Description)
			require.False(t, row.Enabled)
			require.JSONEq(t, string(original), string(row.Schema))
		})
	}

	const custom = "conditional_custom"
	require.NoError(t, store.CreateCustomTool(ctx, &Tool{Key: custom, Description: "original", Schema: original, Agents: []string{"worker"}, Kind: "http"}))
	for _, key := range []string{custom, "missing_migration_tool"} {
		require.NoError(t, store.UpdateSystemToolDescriptionIfMatch(ctx, key, "original", "changed"))
		require.NoError(t, store.AddSystemToolSchemaProperty(ctx, key, "optional", property))
		updated, err := store.UpdateSystemToolSchemaIfMatch(ctx, key, original, json.RawMessage(`{}`))
		require.NoError(t, err)
		require.False(t, updated)
		require.NoError(t, store.ReplaceSystemToolBindings(ctx, key, [][]string{{"worker"}}, []string{"reader"}))
	}
	row, err = store.GetTool(ctx, custom)
	require.NoError(t, err)
	require.Equal(t, "original", row.Description)
	require.JSONEq(t, string(original), string(row.Schema))
	require.Equal(t, []string{"worker"}, row.Agents)
}

// TestCustomToolCRUD exercises create/list/update/delete of a user-defined tool
// (system=false) with kind/exec/deferred.
func TestCustomToolCRUD(t *testing.T) {
	d, _ := initTestDB(t)

	key := "ct_test_tool"
	toolStore := NewToolStoreWithDB(d)
	_ = toolStore.DeleteCustomTool(context.Background(), key) // clean slate

	in := &Tool{
		Key:         key,
		Description: "test",
		Schema:      json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}}}`),
		Agents:      []string{"worker"},
		Enabled:     true,
		Kind:        "script",
		Exec:        json.RawMessage(`{"code":"print(1)"}`),
		Deferred:    true,
	}
	if err := toolStore.CreateCustomTool(context.Background(), in); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _ = toolStore.DeleteCustomTool(context.Background(), key) })

	got, err := toolStore.GetTool(context.Background(), key)
	if err != nil || got == nil {
		t.Fatalf("get after create: %v (nil=%v)", err, got == nil)
	}
	if got.System || got.Kind != "script" || !got.Deferred || len(got.Agents) != 1 {
		t.Fatalf("unexpected row: %+v", got)
	}

	// custom tools appear in ListCustomTools, not among system-only.
	customs, err := toolStore.ListCustomTools()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range customs {
		if c.Key == key {
			found = true
			if c.System {
				t.Fatal("custom tool should have system=false")
			}
		}
	}
	if !found {
		t.Fatal("created tool not in ListCustomTools")
	}

	// update: change kind + disable + rebind.
	in.Kind = "command"
	in.Exec = json.RawMessage(`{"command":"echo hi"}`)
	in.Enabled = false
	in.Agents = []string{"worker", "planner"}
	in.Deferred = false
	if err := toolStore.UpdateCustomTool(context.Background(), in); err != nil {
		t.Fatalf("update: %v", err)
	}
	got2, _ := toolStore.GetTool(context.Background(), key)
	if got2.Kind != "command" || got2.Enabled || got2.Deferred || len(got2.Agents) != 2 {
		t.Fatalf("update not applied: %+v", got2)
	}

	// delete only removes non-system rows.
	if err := toolStore.DeleteCustomTool(context.Background(), key); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if g, _ := toolStore.GetTool(context.Background(), key); g != nil {
		t.Fatal("tool still present after delete")
	}
}

func TestToolUsageLedger(t *testing.T) {
	pg, _ := initTestDB(t)
	d := &DB{Operator: pg.Operator}
	empty, err := NewStatisticsStoreWithDB(d).ToolUsageCounts()
	require.NoError(t, err)
	require.Equal(t, map[string]int{}, empty)
	ledger := NewUsageStoreWithDB(d)
	const (
		toolA = "zz_test_tool_usage_a"
		toolB = "zz_test_tool_usage_b"
	)
	rows := []*ToolUsage{
		{ToolKey: toolA, AgentKey: "worker", TaskID: 991, ExplorationID: 5, IntentID: 7},
		{ToolKey: toolA, AgentKey: "planner", TaskID: 992, ExplorationID: 6},
		{ToolKey: toolA, AgentKey: "chatbot", SessionID: "conv-1"},
		{ToolKey: toolB, AgentKey: "worker", TaskID: 991},
	}
	for _, row := range rows {
		if err := ledger.InsertToolUsage(row); err != nil {
			t.Fatalf("insert %s: %v", row.ToolKey, err)
		}
	}

	counts, err := NewStatisticsStoreWithDB(d).ToolUsageCounts()
	if err != nil {
		t.Fatal(err)
	}
	if got := counts[toolA]; got != 3 {
		t.Errorf("%s calls: want 3, got %d", toolA, got)
	}
	if got := counts[toolB]; got != 1 {
		t.Errorf("%s calls: want 1, got %d", toolB, got)
	}
}

func TestToolSeedsAndBindings(t *testing.T) {
	pg, _ := initTestDB(t)
	d := &DB{Operator: pg.Operator}
	seeds, tools := NewToolSeedStoreWithDB(d), NewToolStoreWithDB(d)
	ctx := t.Context()
	const builtin, custom = "catalog_seed", "catalog_other"
	get := func(key string) *Tool {
		t.Helper()
		row, err := tools.GetTool(ctx, key)
		require.NoError(t, err)
		require.NotNil(t, row)
		return row
	}
	require.NoError(t, seeds.SeedTool(builtin, "owner's ?0", nil, nil))
	row := get(builtin)
	require.JSONEq(t, "{}", string(row.Schema))
	require.Equal(t, []string{}, row.Agents)
	require.Equal(t, "owner's ?0", row.Description)
	require.True(t, row.System && row.Enabled)

	require.NoError(t, tools.UpdateTool(ctx, builtin, "edited", nil, json.RawMessage(`["existing"]`), false))
	require.NoError(t, seeds.SeedTool(builtin, "ignored", nil, nil))
	require.Equal(t, "edited", get(builtin).Description)
	require.NoError(t, tools.CreateCustomTool(ctx, &Tool{Key: custom, Description: "custom", Kind: "http", Agents: []string{"existing"}}))
	for _, key := range []string{builtin, custom} {
		require.NoError(t, seeds.RefreshToolDefaults(key, "upgraded", json.RawMessage(`{"description":"user's ?0"}`)))
	}
	row = get(builtin)
	require.Equal(t, "upgraded", row.Description)
	require.JSONEq(t, `{"description":"user's ?0"}`, string(row.Schema))
	require.False(t, row.Enabled)
	require.Equal(t, []string{"existing"}, row.Agents)
	items, err := tools.ListCustomTools()
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, custom, items[0].Key)
	require.Equal(t, "custom", items[0].Description)

	// A failure on a later key leaves earlier changes in place for a retry.
	const agent = "reader's ?0"
	require.Error(t, seeds.AddAgentToToolBinding(agent, []string{builtin, "bad\x00key", custom}))
	require.Equal(t, []string{"existing", agent}, get(builtin).Agents)
	require.Equal(t, []string{"existing"}, get(custom).Agents)
	require.NoError(t, seeds.AddAgentToToolBinding(agent, []string{builtin, custom, custom}))
	for _, key := range []string{builtin, custom} {
		require.Equal(t, []string{"existing", agent}, get(key).Agents)
	}
	require.NoError(t, seeds.RemoveAgentFromTool(agent, builtin))
	require.Equal(t, []string{"existing"}, get(builtin).Agents)
	require.Equal(t, []string{"existing", agent}, get(custom).Agents)
	require.NoError(t, NewAgentStoreWithDB(d).RemoveAgentFromToolBindings("existing"))
	require.Equal(t, []string{}, get(builtin).Agents)
	require.Equal(t, []string{agent}, get(custom).Agents)
}
