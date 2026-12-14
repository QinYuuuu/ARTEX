package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/guard"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestTaskAuditSelectionAndSnapshotIsolation(t *testing.T) {
	first, second := guard.New(), guard.New()
	input := []byte(`{"command":"printf audit"}`)
	first.Hooks().PreToolUse(t.Context(), "Bash", input)
	first.Hooks().PreToolUse(t.Context(), "Read", []byte(`{"path":"fixture.txt"}`))
	first.Hooks().PostToolUse(t.Context(), "Bash", input, []byte("audit"), false)
	registry := registryForTest(map[string]*Task{
		"7": {TaskInfo: dto.TaskInfo{ID: "7"}, Guard: first},
		"8": {TaskInfo: dto.TaskInfo{ID: "8"}, Guard: second},
		"9": {TaskInfo: dto.TaskInfo{ID: "9"}},
	}, "7")
	want := dto.TaskAudit{Entries: first.Audit(), Attributions: map[string]int{"ok": 1}}
	for _, id := range []string{"", "active", "7"} {
		snapshot, ok := registry.AuditSnapshot(id)
		require.True(t, ok)
		require.Equal(t, want, snapshot)
	}
	snapshot, ok := registry.AuditSnapshot("active")
	require.True(t, ok)
	require.True(t, registry.SelectActive("8"))
	require.Len(t, snapshot.Entries, 2)
	snapshot.Entries[0].Command = "modified"
	snapshot.Attributions["ok"] = 99
	again, ok := registry.AuditSnapshot("7")
	require.True(t, ok)
	require.Equal(t, "printf audit", again.Entries[0].Command)
	require.Equal(t, want, again)
	empty, ok := registry.AuditSnapshot("active")
	require.True(t, ok)
	require.Equal(t, dto.TaskAudit{Entries: []dto.TaskAuditEntry{}, Attributions: map[string]int{}}, empty)
	for _, id := range []string{"missing", " 7 ", "007", "9"} {
		audit, ok := registry.AuditSnapshot(id)
		require.False(t, ok)
		require.Zero(t, audit)
	}
	registry.Write(func(tasks taskruntime.Writer) { tasks.SetActive("") })
	_, ok = registry.AuditSnapshot("active")
	require.False(t, ok)
	_, ok = registry.AuditSnapshot("7")
	require.True(t, ok)
}
