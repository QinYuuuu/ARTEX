package task

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type queueHandle struct {
	fixtureHandle
	queued func() bool
}

func (h queueHandle) LifecycleState() LifecycleState { return LifecycleState{Queued: h.queued()} }

func TestActiveSelectionAndQueueLookup(t *testing.T) {
	var registry taskRegistry
	require.Empty(t, registry.ActiveID())
	registry.write(func(tasks registryWriter) {
		tasks.Put(queueHandle{fixtureHandle: "7", queued: func() bool {
			require.True(t, registry.state().mu.TryLock(), "queue lookup must release the registry lock before reading the handle")
			registry.state().mu.Unlock()
			return true
		}})
	})
	require.True(t, registry.SelectActive("7"))
	for _, id := range []string{"", "007", " 7 ", "missing"} {
		require.False(t, registry.SelectActive(id))
		require.Equal(t, "7", registry.ActiveID())
	}
	queued, exists := registry.TaskQueued("7")
	require.True(t, exists)
	require.True(t, queued)

	registry.write(func(tasks registryWriter) { tasks.Delete("7") })
	require.Empty(t, registry.ActiveID(), "a missing handle must not be reported as active")
	queued, exists = registry.TaskQueued("7")
	require.False(t, exists)
	require.False(t, queued)
}

type explorationHandle struct {
	fixtureHandle
	snapshot func() dto.ExplorationTask
}

func (h explorationHandle) Snapshot() TaskSnapshot {
	value := h.snapshot()
	return TaskSnapshot{Info: dto.TaskInfo{ID: value.ID, ExplorationID: value.ExplorationID, Description: value.Description}, Lifecycle: LifecycleSnapshot{SourceTaskIDs: value.SourceTaskIDs}}
}

func TestResolveExplorationTaskKeepsSelectedHandle(t *testing.T) {
	var registry taskRegistry
	first := dto.ExplorationTask{ID: "7", ExplorationID: 17, Description: "first", SourceTaskIDs: []int64{3}}
	registry.write(func(tasks registryWriter) {
		tasks.Put(explorationHandle{fixtureHandle: "7", snapshot: func() dto.ExplorationTask {
			require.True(t, registry.state().mu.TryLock(), "snapshot must run outside the registry lock")
			registry.state().mu.Unlock()
			require.True(t, registry.SelectActive("8"))
			return first
		}})
		tasks.Put(fixtureHandle("8"))
		tasks.SetActive("7")
	})

	task, ok := registry.ResolveExplorationTask("active")
	require.True(t, ok)
	require.Equal(t, first, task)
	task, ok = registry.ResolveExplorationTask("")
	require.True(t, ok)
	require.Equal(t, "8", task.ID)
	for _, id := range []string{"007", " 7 ", "missing", "ACTIVE"} {
		task, ok = registry.ResolveExplorationTask(id)
		require.False(t, ok)
		require.Zero(t, task)
	}
	registry.write(func(tasks registryWriter) { tasks.SetActive("") })
	for _, id := range []string{"", "active"} {
		_, ok = registry.ResolveExplorationTask(id)
		require.False(t, ok)
	}
	task, ok = registry.ResolveExplorationTask("7")
	require.True(t, ok)
	require.Equal(t, first, task)
}

func TestReportSourceSelection(t *testing.T) {
	var registry taskRegistry
	registry.write(func(tasks registryWriter) {
		tasks.Put(fixtureHandle("7"))
		tasks.Put(fixtureHandle("8"))
		tasks.SetActive("7")
	})
	for _, id := range []string{"", "active", "7"} {
		source, ok := registry.ReportSource(id)
		require.True(t, ok)
		require.Equal(t, "7", source.Description)
	}
	for _, id := range []string{"missing", " 7 ", "007", "ACTIVE"} {
		source, ok := registry.ReportSource(id)
		require.False(t, ok)
		require.Zero(t, source)
	}
	registry.write(func(tasks registryWriter) { tasks.SetActive("") })
	for _, id := range []string{"", "active"} {
		_, ok := registry.ReportSource(id)
		require.False(t, ok)
	}
	source, ok := registry.ReportSource("8")
	require.True(t, ok)
	require.Equal(t, "8", source.Description)
}

type reportHandle struct {
	fixtureHandle
	read func() dto.TaskReportSource
}

func (h reportHandle) Info() dto.TaskInfo {
	value := h.read()
	return dto.TaskInfo{ID: h.TaskID(), ExplorationID: value.ExplorationID, Description: value.Description, Goal: value.Goal}
}

func TestReportSourceRetainsSelectedHandleDuringSwitch(t *testing.T) {
	var registry taskRegistry
	first := dto.TaskReportSource{Description: "first", Goal: "original", ExplorationID: 17}
	reading, resume := make(chan struct{}), make(chan struct{})
	registry.write(func(tasks registryWriter) {
		tasks.Put(reportHandle{fixtureHandle: "7", read: func() dto.TaskReportSource {
			close(reading)
			<-resume
			return first
		}})
		tasks.Put(fixtureHandle("8"))
		tasks.SetActive("7")
	})
	done := make(chan dto.TaskReportSource, 1)
	go func() {
		source, _ := registry.ReportSource("active")
		done <- source
	}()
	<-reading
	if !registry.state().mu.TryLock() {
		close(resume)
		t.Fatal("reading the selected task must not block a selection change")
	}
	registry.state().mu.Unlock()
	switched := registry.SelectActive("8")
	close(resume)
	require.True(t, switched)
	require.Equal(t, first, <-done)
	next, ok := registry.ReportSource("")
	require.True(t, ok)
	require.Equal(t, "8", next.Description)
}

type auditHandle struct {
	fixtureHandle
	snapshot func() (dto.TaskAudit, bool)
}

func (h auditHandle) AuditSnapshot() (dto.TaskAudit, bool) { return h.snapshot() }

func TestAuditSnapshotKeepsSelectionAndReleasesRegistryLock(t *testing.T) {
	var registry taskRegistry
	want := dto.TaskAudit{Entries: []dto.TaskAuditEntry{{TS: 1}}, Attributions: map[string]int{"ok": 1}}
	registry.write(func(tasks registryWriter) {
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

func TestNotifyActiveReleasesLockAndFollowsSelection(t *testing.T) {
	var registry taskRegistry
	var notified []string
	registry.NotifyActive()
	registry.write(func(tasks registryWriter) {
		for _, id := range []string{"7", "8"} {
			tasks.Put(workspaceHandle{fixtureHandle: fixtureHandle(id), notify: func() {
				require.True(t, registry.state().mu.TryLock())
				registry.state().mu.Unlock()
				notified = append(notified, id)
			}})
		}
		tasks.SetActive("7")
	})
	registry.NotifyActive()
	require.True(t, registry.SelectActive("8"))
	registry.NotifyActive()
	registry.write(func(tasks registryWriter) { tasks.Delete("8") })
	registry.NotifyActive()
	require.Equal(t, []string{"7", "8"}, notified)
}
