package task

import (
	"fmt"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type fixtureHandle string

func (h fixtureHandle) PinnedUnix() int64          { return 0 }
func (h fixtureHandle) DisplayState() DisplayState { return DisplayState{} }
func (h fixtureHandle) TaskSnapshot(status string) dto.Task {
	return dto.Task{ID: h.TaskID(), Status: status}
}

func (h fixtureHandle) TaskID() string                         { return string(h) }
func (h fixtureHandle) TaskExplorationID() int64               { return 70 }
func (h fixtureHandle) LifecycleState() LifecycleState         { return LifecycleState{} }
func (h fixtureHandle) Lifecycle() Lifecycle                   { return Lifecycle{} }
func (h fixtureHandle) ApplyLifecycle(Lifecycle)               {}
func (h fixtureHandle) TaskLLMState() LLMState                 { return LLMState{} }
func (h fixtureHandle) SetTaskLLMState(LLMState)               {}
func (h fixtureHandle) NotifyCancelled(int64, string, string)  {}
func (h fixtureHandle) SourceIDs() []int64                     { return nil }
func (h fixtureHandle) TaskCoverageEnabled() bool              { return false }
func (h fixtureHandle) AuditSnapshot() (dto.TaskAudit, bool)   { return dto.TaskAudit{}, false }
func (h fixtureHandle) RemoveSource(int64)                     {}
func (h fixtureHandle) NotifyGoal([]string)                    {}
func (h fixtureHandle) NotifyGoalEdited(string, string)        {}
func (h fixtureHandle) NotifyGoalDeleted(string)               {}
func (h fixtureHandle) Notify()                                {}
func (h fixtureHandle) IsQueued() bool                         { return false }
func (h fixtureHandle) SetMetadata(dto.TaskMetadata)           {}
func (h fixtureHandle) UpdateCompanyIDs(func([]int64) []int64) {}

func (h fixtureHandle) ExplorationSnapshot() dto.ExplorationTask {
	return dto.ExplorationTask{ID: h.TaskID(), ExplorationID: h.TaskExplorationID()}
}

func (h fixtureHandle) ReportSource() dto.TaskReportSource {
	return dto.TaskReportSource{Description: h.TaskID(), ExplorationID: h.TaskExplorationID()}
}

func (h fixtureHandle) UpdateCategory(func(*int64, string) (*int64, string)) {}

type sourceHandle struct {
	fixtureHandle
	read func() []int64
}

func (h sourceHandle) SourceIDs() []int64 { return h.read() }

func TestTaskSourcesUseExactIDAndReleaseRegistryLock(t *testing.T) {
	var registry Registry
	task := sourceHandle{fixtureHandle: "7", read: func() []int64 {
		require.True(t, registry.state().mu.TryLock(), "source snapshot must run outside the registry lock")
		registry.state().mu.Unlock()
		return []int64{3, 1}
	}}
	registry.Write(func(tasks Writer) {
		tasks.Put(task)
		tasks.SetActive("7")
	})
	for _, id := range []string{"", "active", "007", " 7 ", "missing"} {
		require.Nil(t, registry.TaskSources(id))
	}
	require.Equal(t, []int64{3, 1}, registry.TaskSources("7"))
	registry.Write(func(tasks Writer) { tasks.Delete("7") })
	require.Nil(t, registry.TaskSources("7"))
}

func TestRegistryExistsAndExplorationIDUseExactIDs(t *testing.T) {
	var r Registry
	r.Write(func(w Writer) {
		w.Put(fixtureHandle("7"))
		w.SetActive("7")
	})
	for _, id := range []string{"", "active", "007", " 7 ", "8"} {
		require.False(t, r.Exists(id))
		explorationID, ok := r.ExplorationID(id)
		require.False(t, ok)
		require.Zero(t, explorationID)
	}
	require.True(t, r.Exists("7"))
	explorationID, ok := r.ExplorationID("7")
	require.True(t, ok)
	require.EqualValues(t, 70, explorationID)

	r.Write(func(w Writer) { w.Delete("7") })
	require.False(t, r.Exists("7"))
	_, ok = r.ExplorationID("7")
	require.False(t, ok)
}

func TestRegistryLookupExactAndLifecycleStatus(t *testing.T) {
	var r Registry
	active := &controlHandle{fixtureHandle: "7", state: LifecycleState{Status: "running"}}
	r.Write(func(w Writer) {
		w.Put(active)
		w.SetActive("7")
	})
	task, ok := r.LookupExact("7")
	require.True(t, ok)
	require.Same(t, active, task)
	require.Equal(t, "running", r.LifecycleStatus("7"))
	// Display status is derived independently of the raw lifecycle field.
	q := &Queries{registry: &r}
	require.Equal(t, "created", q.Get("7").Status)
	for _, id := range []string{"", "active", "007", "unknown"} {
		task, ok := r.LookupExact(id)
		require.False(t, ok)
		require.Nil(t, task)
		require.Empty(t, r.LifecycleStatus(id))
	}
	require.Same(t, active, r.Resolve(""))
	require.Same(t, active, r.Resolve("active"))
	require.Nil(t, r.Resolve("unknown"))
	r.Forget("7", 7)
	task, ok = r.LookupExact("7")
	require.False(t, ok)
	require.Nil(t, task)
	require.Empty(t, r.LifecycleStatus("7"))
}

func TestRegistryPublicationIsAtomic(t *testing.T) {
	var r Registry
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 100 {
				handle := fixtureHandle(fmt.Sprintf("%d-%d", i, j))
				r.Write(func(tasks Writer) {
					tasks.Delete(tasks.ActiveID())
					tasks.Put(handle)
					tasks.SetActive(handle.TaskID())
				})
				r.Read(func(tasks View) {
					items := tasks.List()
					if len(items) != 1 || tasks.Active() != items[0] {
						t.Error("reader observed a partially published selection")
					}
					// A caller owns this slice, not registry membership.
					items[0] = fixtureHandle("changed")
					if tasks.Active() == items[0] {
						t.Error("List exposed registry storage")
					}
				})
			}
		}()
	}
	wg.Wait()
}

func TestRegistrySelectionAndIsolation(t *testing.T) {
	var first, second Registry
	first.Write(func(tasks Writer) {
		tasks.Put(fixtureHandle("1"))
		require.True(t, tasks.SetActive("1"))
		require.False(t, tasks.SetActive("missing"))
		require.Equal(t, "1", tasks.ActiveID())
	})
	second.Read(func(tasks View) { require.Empty(t, tasks.List()); require.Nil(t, tasks.Active()) })
	first.Read(func(tasks View) { require.Equal(t, fixtureHandle("1"), tasks.Active()) })
	first.Write(func(tasks Writer) {
		require.True(t, tasks.SetActive(""))
		require.Nil(t, tasks.Active())
		require.NotNil(t, tasks.Get("1"))
	})
	require.Same(t, Get(), Get(), "accessing the process registry must not replace it")
}
