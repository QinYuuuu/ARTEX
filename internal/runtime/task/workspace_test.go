package task

import (
	"errors"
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

type goalHandle struct {
	fixtureHandle
	added   func([]string)
	deleted func(string)
	edited  func(string, string)
}

func (h goalHandle) NotifyGoal(texts []string)     { h.added(texts) }
func (h goalHandle) NotifyGoalDeleted(text string) { h.deleted(text) }

func TestGoalDeletionTargetKeepsOriginalHandle(t *testing.T) {
	var registry Registry
	var deleted []string
	original := goalHandle{fixtureHandle: "7", deleted: func(text string) {
		require.True(t, registry.state().mu.TryLock())
		registry.state().mu.Unlock()
		deleted = append(deleted, text)
	}}
	registry.Write(func(w Writer) { w.Put(original); w.SetActive("7") })
	for _, id := range []string{"", "active", "007", " 7 ", "8"} {
		_, notify, ok := registry.GoalDeletionTarget(id)
		require.False(t, ok)
		require.Nil(t, notify)
	}
	expID, notify, ok := registry.GoalDeletionTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)
	registry.Write(func(w Writer) { w.Put(fixtureHandle("7")) })
	notify("first")
	require.Equal(t, []string{"first"}, deleted)
}

func (h goalHandle) NotifyGoalEdited(oldText, newText string) { h.edited(oldText, newText) }

func TestGoalWritesNotifyBeforeResumingOriginalTask(t *testing.T) {
	var registry Registry
	var events []string
	original := &goalHandle{fixtureHandle: "7", added: func(texts []string) {
		require.True(t, registry.state().mu.TryLock())
		registry.state().mu.Unlock()
		require.Equal(t, []string{"added"}, texts)
		events = append(events, "added")
	}, edited: func(oldText, newText string) {
		require.True(t, registry.state().mu.TryLock())
		registry.state().mu.Unlock()
		events = append(events, oldText, newText)
	}}
	registry.Write(func(w Writer) { w.Put(original); w.SetActive("7") })
	_, _, ok := registry.GoalAdditionTarget("7")
	require.False(t, ok)
	_, _, ok = registry.GoalEditTarget("7")
	require.False(t, ok)
	registry.execution = &Execution{Admission: Admission{Admit: func(h Handle, mode string) (bool, error) {
		require.Same(t, original, h)
		events = append(events, mode)
		return false, errors.New("admission failed after commit")
	}}}
	for _, id := range []string{"", "active", "007", "8"} {
		_, add, ok := registry.GoalAdditionTarget(id)
		require.False(t, ok)
		require.Nil(t, add)
		_, publish, ok := registry.GoalEditTarget(id)
		require.False(t, ok)
		require.Nil(t, publish)
	}
	expID, add, ok := registry.GoalAdditionTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)
	expID, publish, ok := registry.GoalEditTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)
	registry.Write(func(w Writer) { w.Put(fixtureHandle("7")) })
	add("added")
	publish("old", "new")
	require.Equal(t, []string{"added", "resume", "old", "new", "resume"}, events)
}
