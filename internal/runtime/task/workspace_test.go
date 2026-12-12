package task

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type workspaceHandle struct {
	fixtureHandle
	notify func()
}

func (h workspaceHandle) TaskCoverageEnabled() bool { return true }
func (h workspaceHandle) Notify()                   { h.notify() }

func TestWorkspaceUsesExactIDsAndNotifiesAfterUnlock(t *testing.T) {
	var registry Registry
	notifications := 0
	task := workspaceHandle{fixtureHandle: "7", notify: func() {
		require.True(t, registry.state().mu.TryLock(), "notification must run outside the registry lock")
		registry.state().mu.Unlock()
		notifications++
	}}
	registry.Write(func(tasks Writer) {
		tasks.Put(task)
		tasks.SetActive("7")
	})
	for _, id := range []string{"", "active", "007", " 7 ", "8"} {
		work, ok := registry.WorkContext(id)
		require.False(t, ok)
		require.Zero(t, work)
		registry.Notify(id)
	}
	require.Zero(t, notifications)
	work, ok := registry.WorkContext("7")
	require.True(t, ok)
	require.Equal(t, dto.TaskWorkContext{ID: 7, ExplorationID: 70, CoverageEnabled: true}, work)
	registry.Notify("7")
	require.Equal(t, 1, notifications)

	registry.Write(func(tasks Writer) { tasks.Delete("7") })
	registry.Notify("7")
	require.Equal(t, 1, notifications, "removed handles must not be notified")
}

type auditHandle struct {
	fixtureHandle
	snapshot func() (dto.TaskAudit, bool)
}

func (h auditHandle) AuditSnapshot() (dto.TaskAudit, bool) { return h.snapshot() }

func TestAuditSnapshotKeepsSelectionAndReleasesRegistryLock(t *testing.T) {
	var registry Registry
	want := dto.TaskAudit{Entries: []dto.TaskAuditEntry{{TS: 1}}, Attributions: map[string]int{"ok": 1}}
	registry.Write(func(tasks Writer) {
		tasks.Put(auditHandle{fixtureHandle: "7", snapshot: func() (dto.TaskAudit, bool) {
			require.True(t, registry.state().mu.TryLock(), "audit must run outside the registry lock")
			registry.state().mu.Unlock()
			require.True(t, registry.SelectActive("8"))
			return want, true
		}})
		tasks.Put(fixtureHandle("8"))
		tasks.SetActive("7")
	})
	got, ok := registry.AuditSnapshot("missing")
	require.False(t, ok)
	require.Zero(t, got)
	got, ok = registry.AuditSnapshot("active")
	require.True(t, ok)
	require.Equal(t, want, got)
	require.Equal(t, "8", registry.ActiveID())
	_, ok = registry.AuditSnapshot("")
	require.False(t, ok, "the newly selected task has no audit data source")
}
