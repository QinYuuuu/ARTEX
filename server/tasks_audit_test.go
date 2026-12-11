package server

import (
	"encoding/json"
	"testing"

	"github.com/Autumn-27/artex/guard"
	"github.com/stretchr/testify/require"
)

func TestTaskAuditSelectionAndSnapshotIsolation(t *testing.T) {
	first, second := guard.New(), guard.New()
	input := []byte(`{"command":"printf audit"}`)
	first.Hooks().PreToolUse(t.Context(), "Bash", input)
	first.Hooks().PreToolUse(t.Context(), "Read", []byte(`{"path":"fixture.txt"}`))
	first.Hooks().PostToolUse(t.Context(), "Bash", input, []byte("audit"), false)
	s := &Server{m: &Manager{taskRuntime: registryForTest(map[string]*Task{
		"7": {ID: "7", Guard: first},
		"8": {ID: "8", Guard: second},
	}, "7"),
	}}
	runtime := s.tasksRuntime()
	for _, id := range []string{"", "active", "7"} {
		reader, ok := runtime.ResolveAuditTask(id)
		require.True(t, ok)
		want, err := json.Marshal(first.Audit())
		require.NoError(t, err)
		got, err := json.Marshal(reader.Audit())
		require.NoError(t, err)
		require.JSONEq(t, string(want), string(got))
		require.Equal(t, map[string]int{"ok": 1}, reader.Attributions())
	}
	reader, ok := runtime.ResolveAuditTask("active")
	require.True(t, ok)
	require.True(t, runtime.SetActive("8"))
	require.Len(t, reader.Audit(), 2, "the reader remains bound to the original task")
	entries, attributions := reader.Audit(), reader.Attributions()
	entries[0].Command = "modified"
	attributions["ok"] = 99
	require.Equal(t, "printf audit", reader.Audit()[0].Command)
	require.Equal(t, 1, reader.Attributions()["ok"])
	empty, ok := runtime.ResolveAuditTask("active")
	require.True(t, ok)
	require.NotNil(t, empty.Audit())
	require.Empty(t, empty.Audit())
	require.NotNil(t, empty.Attributions())
	require.Empty(t, empty.Attributions())
	for _, id := range []string{"missing", " 7 ", "007"} {
		_, ok := runtime.ResolveAuditTask(id)
		require.False(t, ok)
	}
	clearActiveForTest(s.m)
	_, ok = runtime.ResolveAuditTask("active")
	require.False(t, ok)
	_, ok = runtime.ResolveAuditTask("7")
	require.True(t, ok)
}
