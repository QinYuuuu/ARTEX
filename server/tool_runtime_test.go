package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/agent"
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
	rt := &Runtime{pg: pg, assets: db.NewAssetStoreWithDB(pg)}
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
	toolStore := db.NewToolStoreWithDB(pg)
	require.NoError(t, toolStore.CreateCustomTool(t.Context(), row))
	next, bindings := provider()
	require.Len(t, next, len(tools)+1)
	require.Equal(t, row.Key, next[len(tools)].Name())
	require.Equal(t, row.Agents, bindings[row.Key])
	require.NoError(t, toolStore.DeleteCustomTool(t.Context(), row.Key))
	again, bindings := provider()
	require.Len(t, again, len(tools))
	require.Empty(t, bindings)
}

func names(tools []actool.CoreTool) map[string]actool.CoreTool {
	m := map[string]actool.CoreTool{}
	for _, t := range tools {
		m[t.Name()] = t
	}
	return m
}

// TestWireTools verifies against isolated PostgreSQL: wireTools seeds the
// catalog, ToolResolve keeps record_fact for worker but drops it for planner (not
// bound), and an edited description + injected default flow through.
func TestWireTools(t *testing.T) {
	pg := tests.InitTestDB(t)

	wireTools(pg, nil) // nil domainReg: test only covers filter/decoration, not injection
	t.Cleanup(func() { agent.ToolResolve = nil })
	// Prevent interactive-shell Bash decoration: if the worker agent has
	// interactive_shell=true in the DB, ToolResolve would append a note to
	// Bash's description. Disable that for this test so the undecorated
	// pass-through assertion holds regardless of DB state.
	t.Setenv("AGENT_CORE_DISABLE_INTERACTIVE_SHELL", "1")

	// Seeding populated the catalog.
	toolStore := db.NewToolStoreWithDB(pg)
	rf, err := toolStore.GetTool(context.Background(), "record_fact")
	if err != nil || rf == nil {
		t.Fatalf("record_fact not seeded: %v", err)
	}

	// Build a base as the worker does: its domain tools + defaults, resolved for
	// "worker" then for "planner".
	ts := agent.NewToolSet(nil, "")
	base := append(ts.WorkerTools(), actool.DefaultTools()...)
	ctx := context.Background()

	worker := names(agent.ToolResolve(ctx, "worker", base))
	if _, ok := worker["record_fact"]; !ok {
		t.Error("worker lost record_fact")
	}
	// SDK generic tools aren't seeded → ToolResolve passes them through unchanged
	// (same object, original description — not decorated). No startup prune touches
	// non-catalog rows, so future user-defined custom tools survive too.
	if bash, ok := worker["Bash"]; !ok {
		t.Error("worker lost Bash (should pass through)")
	} else if bash.Description() != actool.NewBash().Description() {
		t.Error("Bash should pass through undecorated, but description changed")
	}
	// planner is not bound to record_fact → resolving a base that contains it drops it.
	planner := names(agent.ToolResolve(ctx, "planner", base))
	if _, ok := planner["record_fact"]; ok {
		t.Error("planner should not get record_fact (not bound)")
	}

	// Edit description + add a default to a scalar param, then confirm the resolved
	// worker tool reflects both. Restore from code default on cleanup.
	t.Cleanup(func() {
		_ = toolStore.UpsertToolForce(context.Background(), rf.Key, rf.Description, rf.Schema, mustJSON(rf.Agents))
	})
	var schema map[string]any
	_ = json.Unmarshal(rf.Schema, &schema)
	if props, ok := schema["properties"].(map[string]any); ok {
		if conf, ok := props["confidence"].(map[string]any); ok {
			conf["default"] = "inferred"
		}
	}
	edited := mustJSON(schema)
	if err := toolStore.UpdateTool(context.Background(), rf.Key, "EDITED DESC", edited, mustJSON([]string{"worker"}), true); err != nil {
		t.Fatal(err)
	}

	worker2 := names(agent.ToolResolve(ctx, "worker", base))
	got := worker2["record_fact"]
	if got == nil {
		t.Fatal("record_fact missing after edit")
	}
	if got.Description() != "EDITED DESC" {
		t.Errorf("description = %q, want EDITED DESC", got.Description())
	}
	// Default injection: omit confidence → handler input should carry the default.
	// We can't run the real handler (nil store), but InputSchema must show the default.
	sc := got.InputSchema()
	props := sc["properties"].(map[string]any)
	conf := props["confidence"].(map[string]any)
	if conf["default"] != "inferred" {
		t.Errorf("confidence.default = %v, want inferred", conf["default"])
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func TestMeterToolRecordsAttributionAndDelegates(t *testing.T) {
	calls := 0
	base := actool.Build(actool.Spec{
		Name: "record_fact",
		Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
			calls++
			return actool.Result{}, nil
		},
	})
	recorder := mockdb.NewMockUsageStore(t)
	recorder.EXPECT().InsertToolUsage(&db.ToolUsage{
		ToolKey: "record_fact", AgentKey: "worker", TaskID: 42, ExplorationID: 8, IntentID: 9, SessionID: "session-1",
	}).Return(nil).Once()
	ri := agent.RunInfo{TaskID: 42, ExplorationID: 8, IntentID: 9, SessionID: "session-1"}
	wrapped := meterTool(base, recorder, "record_fact", "worker", ri)

	if _, err := wrapped.Call(context.Background(), json.RawMessage(`{"secret":"not persisted"}`), nil); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("delegate calls: want 1, got %d", calls)
	}
}

func TestMeterToolFailureDoesNotBreakInvocation(t *testing.T) {
	calls := 0
	base := actool.Build(actool.Spec{
		Name: "list_facts",
		Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
			calls++
			return actool.Result{}, nil
		},
	})
	recorder := mockdb.NewMockUsageStore(t)
	recorder.EXPECT().InsertToolUsage(&db.ToolUsage{ToolKey: "list_facts", AgentKey: "worker"}).
		Return(errors.New("ledger unavailable")).Once()
	wrapped := meterTool(base, recorder, "list_facts", "worker", agent.RunInfo{})

	if _, err := wrapped.Call(context.Background(), nil, nil); err != nil {
		t.Fatalf("metering error leaked into tool call: %v", err)
	}
	if calls != 1 {
		t.Fatalf("delegate calls: want 1, got %d", calls)
	}
}
