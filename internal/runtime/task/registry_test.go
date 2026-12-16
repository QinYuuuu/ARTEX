package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/hook"
	"github.com/stretchr/testify/require"
)

type fixtureHandle string

func (h fixtureHandle) Info() dto.TaskInfo {
	return dto.TaskInfo{ID: h.TaskID(), Description: h.TaskID(), ExplorationID: 70}
}
func (h fixtureHandle) Snapshot() TaskSnapshot { return TaskSnapshot{Info: h.Info()} }

func (h fixtureHandle) TaskID() string                           { return string(h) }
func (h fixtureHandle) LifecycleState() LifecycleState           { return LifecycleState{} }
func (h fixtureHandle) updateLifecycle(func(*LifecycleSnapshot)) {}
func (h fixtureHandle) TaskLLMState() LLMState                   { return LLMState{} }
func (h fixtureHandle) SetTaskLLMState(LLMState)                 {}
func (h fixtureHandle) NotifyCancelled(int64, string, string)    {}
func (h fixtureHandle) AuditSnapshot() (dto.TaskAudit, bool)     { return dto.TaskAudit{}, false }
func (h fixtureHandle) RemoveSource(int64)                       {}
func (h fixtureHandle) NotifyGoal([]string)                      {}
func (h fixtureHandle) NotifyGoalEdited(string, string)          {}
func (h fixtureHandle) NotifyGoalDeleted(string)                 {}
func (h fixtureHandle) Notify()                                  {}
func (h fixtureHandle) SetMetadata(dto.TaskMetadata)             {}
func (h fixtureHandle) UpdateCompanyIDs(func([]int64) []int64)   {}

func (h fixtureHandle) UpdateCategory(func(*int64, string) (*int64, string)) {}

func (h fixtureHandle) SnapshotLifecycle() LifecycleSnapshot  { return LifecycleSnapshot{} }
func (h fixtureHandle) Hooks() *hook.Registry                 { return nil }
func (h fixtureHandle) Wakeups() <-chan struct{}              { return nil }
func (h fixtureHandle) DrainTriggers() []dto.TaskTriggerEvent { return nil }
func (h fixtureHandle) NotifyDone(int64)                      {}
func (h fixtureHandle) NotifyFinding(int64, string)           {}
func (h fixtureHandle) NotifyHint([]string)                   {}

type sourceHandle struct {
	fixtureHandle
	read func() []int64
}

func (h sourceHandle) Snapshot() TaskSnapshot {
	out := h.fixtureHandle.Snapshot()
	out.Lifecycle.SourceTaskIDs = h.read()
	return out
}

func TestTaskSourcesUseExactIDAndReleaseRegistryLock(t *testing.T) {
	var registry taskRegistry
	task := sourceHandle{fixtureHandle: "7", read: func() []int64 {
		require.True(t, registry.state().mu.TryLock(), "source snapshot must run outside the registry lock")
		registry.state().mu.Unlock()
		return []int64{3, 1}
	}}
	registry.write(func(tasks registryWriter) {
		tasks.Put(task)
		tasks.SetActive("7")
	})
	for _, id := range []string{"", "active", "007", " 7 ", "missing"} {
		require.Nil(t, registry.TaskSources(id))
	}
	require.Equal(t, []int64{3, 1}, registry.TaskSources("7"))
	registry.write(func(tasks registryWriter) { tasks.Delete("7") })
	require.Nil(t, registry.TaskSources("7"))
}

func TestRegistryExistsAndExplorationIDUseExactIDs(t *testing.T) {
	var r taskRegistry
	r.write(func(w registryWriter) {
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

	r.write(func(w registryWriter) { w.Delete("7") })
	require.False(t, r.Exists("7"))
	_, ok = r.ExplorationID("7")
	require.False(t, ok)
}

func TestRegistryLookupExactAndLifecycleStatus(t *testing.T) {
	var r taskRegistry
	active := &controlHandle{fixtureHandle: "7", state: LifecycleSnapshot{Status: "running"}}
	r.write(func(w registryWriter) {
		w.Put(active)
		w.SetActive("7")
	})
	task, ok := r.LookupExact("7")
	require.True(t, ok)
	require.Same(t, active, task)
	require.Equal(t, "running", r.LifecycleStatus("7"))
	// Display status is derived independently of the raw lifecycle field.
	require.Equal(t, "created", r.Get("7").Status)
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
	var r taskRegistry
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 100 {
				handle := fixtureHandle(fmt.Sprintf("%d-%d", i, j))
				r.write(func(tasks registryWriter) {
					tasks.Delete(tasks.ActiveID())
					tasks.Put(handle)
					tasks.SetActive(handle.TaskID())
				})
				r.read(func(tasks registryView) {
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
	first, second := NewRegistry().(*taskRegistry), NewRegistry()
	first.write(func(tasks registryWriter) {
		tasks.Put(fixtureHandle("1"))
		require.True(t, tasks.SetActive("1"))
		require.False(t, tasks.SetActive("missing"))
		require.Equal(t, "1", tasks.ActiveID())
	})
	require.Empty(t, second.Ordered())
	require.Nil(t, second.Resolve("active"))
	first.read(func(tasks registryView) { require.Equal(t, fixtureHandle("1"), tasks.Active()) })
	first.write(func(tasks registryWriter) {
		require.True(t, tasks.SetActive(""))
		require.Nil(t, tasks.Active())
		require.NotNil(t, tasks.Get("1"))
	})
	require.Same(t, Get(), Get(), "accessing the process registry must not replace it")
}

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

type queryHandle struct {
	fixtureHandle
	pin   int64
	state LifecycleState
	llm   LLMState
}

func (h queryHandle) Snapshot() TaskSnapshot {
	out := h.fixtureHandle.Snapshot()
	out.Lifecycle.PinnedAt = h.pin
	return out
}
func (h queryHandle) LifecycleState() LifecycleState { return h.state }
func (h queryHandle) TaskLLMState() LLMState         { return h.llm }

func TestTaskDisplayStatusPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		state                  LifecycleState
		exhausted              bool
		paused, started, ready bool
		want                   string
	}{
		{"terminal", LifecycleState{Status: "timeout", Terminal: true, Queued: true, Paused: true}, false, true, true, true, "timeout"},
		{"queued", LifecycleState{Queued: true, Paused: true}, false, true, true, true, "queued"},
		{"paused", LifecycleState{Paused: true}, false, false, true, true, "paused"},
		{"engine paused", LifecycleState{}, true, true, true, true, "paused"},
		{"exhausted but started", LifecycleState{}, true, false, true, false, "running"},
		{"exhausted before start", LifecycleState{}, true, false, false, false, "created"},
		{"started without model", LifecycleState{}, false, false, true, false, "created"},
		{"ready before start", LifecycleState{}, false, false, false, true, "created"},
		{"ready and started", LifecycleState{}, false, false, true, true, "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := &taskRegistry{}
			task := queryHandle{fixtureHandle: "7", state: tc.state}
			if tc.exhausted {
				task.llm.FailoverState = "chain_exhausted"
			}
			registry.write(func(w registryWriter) { w.Put(task) })
			engine := testEngine()
			if tc.paused {
				engine.Pause("7", PauseByUser)
			}
			if tc.started {
				startIdleTask(t, engine.resources.Runs, task)
			}
			engine.resources.Resolve = func(h Handle) (*agent.Planner, *agent.Worker) {
				require.Equal(t, task, h)
				require.False(t, tc.state.Terminal)
				require.False(t, tc.state.Queued || tc.state.Paused || tc.paused || (tc.exhausted && tc.started))
				require.True(t, registry.state().mu.TryLock(), "readiness must run outside the membership lock")
				registry.state().mu.Unlock()
				if tc.ready {
					return readyForAdmission(h)
				}
				return nil, nil
			}
			registry.readEngine = engine
			status, ok := registry.TaskStatus("7")
			require.True(t, ok)
			require.Equal(t, tc.want, status)
			require.Equal(t, status, registry.Get("7").Status)
			require.Equal(t, status, registry.List()[0].Status)
		})
	}
}

func TestTaskQueriesOrderingAndExactIDs(t *testing.T) {
	r := &taskRegistry{}
	require.Equal(t, []TaskSnapshot{}, r.List())
	r.write(func(w registryWriter) {
		for id, pin := range map[string]int64{"2": 0, "10": 0, "4": 100, "11": 100, "1": 200} {
			w.Put(queryHandle{fixtureHandle: fixtureHandle(id), pin: pin})
		}
		w.SetActive("1")
	})
	var ids []string
	for _, task := range r.List() {
		ids = append(ids, task.Info.ID)
	}
	require.Equal(t, []string{"1", "11", "4", "10", "2"}, ids)
	require.Equal(t, "1", r.Get("1").Info.ID)
	_, ok := r.TaskStatus("1")
	require.False(t, ok, "keep persisted status when the engine is unavailable")
	r.readEngine = testEngine()
	r.readEngine.resources.Resolve = readyForAdmission
	for _, id := range []string{"", "active", "01", " 1 ", "missing"} {
		require.Nil(t, r.Get(id))
		_, ok := r.TaskStatus(id)
		require.False(t, ok)
	}
}

func TestRegistryOrderedReturnsFreshList(t *testing.T) {
	var r taskRegistry
	pinned := queryHandle{fixtureHandle: "1", pin: 42}
	older, newer := fixtureHandle("9"), fixtureHandle("10")
	r.write(func(w registryWriter) {
		w.Put(older)
		w.Put(newer)
		w.Put(pinned)
	})
	list := r.Ordered()
	require.Equal(t, []Handle{pinned, newer, older}, list)
	list[0] = nil
	require.Equal(t, pinned, r.Ordered()[0])
	r.Forget("1", 1)
	require.Equal(t, []Handle{newer, older}, r.Ordered())
}

func TestTaskQueriesReadEngineAfterRemoval(t *testing.T) {
	r := &taskRegistry{}
	r.write(func(w registryWriter) { w.Put(fixtureHandle("7")) })
	require.False(t, r.IsDeleting("7"))
	require.Zero(t, r.LastActivity("7"))

	r.readEngine = testEngine()
	r.readEngine.Touch(r.exact("7"))
	last := r.readEngine.LastActivity("7")
	require.NotZero(t, last)
	require.True(t, r.readEngine.resources.Runs.BeginDelete("7"))
	r.write(func(w registryWriter) { w.Delete("7") })
	require.True(t, r.IsDeleting("7"))
	require.False(t, r.IsDeleting("8"))
	require.Equal(t, last, r.LastActivity("7"))
}

func TestObservationKeepsSelectionAcrossRegistryChanges(t *testing.T) {
	r := &taskRegistry{}
	r.write(func(w registryWriter) {
		w.Put(fixtureHandle("7"))
		w.Put(fixtureHandle("8"))
		w.SetActive("7")
	})
	e := testEngine()
	r.readEngine = e
	e.resources.Resolve = func(h Handle) (*agent.Planner, *agent.Worker) {
		if h.TaskID() == "7" {
			return readyForAdmission(h)
		}
		return nil, nil
	}
	startIdleTask(t, e.resources.Runs, r.exact("7"))
	e.Touch(r.exact("7"))
	e.BeginLLMCall("7")
	e.BeginLLMCall("7")
	require.False(t, r.Ready())
	obs, ok := r.ResolveTask("active")
	require.True(t, ok)
	require.True(t, obs.Ready())
	r.write(func(w registryWriter) { w.SetActive("8"); w.Delete("7") })
	require.Equal(t, "7", obs.TaskID())
	require.Equal(t, dto.TaskInfo{ID: "7", Description: "7", ExplorationID: 70}, obs.Info())
	require.Equal(t, EngineState{Ready: true, Started: true, LastActivity: e.LastActivity("7"), ActiveCalls: 2}, obs.State())
	next, ok := r.ResolveTask("")
	require.True(t, ok)
	require.Equal(t, "8", next.TaskID())
	require.Equal(t, "8", next.Info().ID)
	require.False(t, next.Ready())
	_, ok = r.ResolveTask("7")
	require.False(t, ok)
}

func TestObservationWithoutEngine(t *testing.T) {
	r := &taskRegistry{}
	r.write(func(w registryWriter) { w.Put(fixtureHandle("7")) })
	require.False(t, r.Ready())
	obs, ok := r.ResolveTask("7")
	require.True(t, ok)
	require.Equal(t, "7", obs.Info().ID)
	require.False(t, obs.Ready())
	require.Zero(t, obs.State())
}

type workspaceHandle struct {
	fixtureHandle
	notify func()
}

func (h workspaceHandle) Info() dto.TaskInfo {
	info := h.fixtureHandle.Info()
	info.CoverageEnabled = true
	return info
}
func (h workspaceHandle) Notify() { h.notify() }

func TestWorkspaceUsesExactIDsAndNotifiesAfterUnlock(t *testing.T) {
	var registry taskRegistry
	notifications := 0
	task := workspaceHandle{fixtureHandle: "7", notify: func() {
		require.True(t, registry.state().mu.TryLock(), "notification must run outside the registry lock")
		registry.state().mu.Unlock()
		notifications++
	}}
	registry.write(func(tasks registryWriter) {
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

	registry.write(func(tasks registryWriter) { tasks.Delete("7") })
	registry.Notify("7")
	require.Equal(t, 1, notifications, "removed handles must not be notified")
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
	var registry taskRegistry
	var deleted []string
	original := goalHandle{fixtureHandle: "7", deleted: func(text string) {
		require.True(t, registry.state().mu.TryLock())
		registry.state().mu.Unlock()
		deleted = append(deleted, text)
	}}
	registry.write(func(w registryWriter) { w.Put(original); w.SetActive("7") })
	for _, id := range []string{"", "active", "007", " 7 ", "8"} {
		_, notify, ok := registry.GoalDeletionTarget(id)
		require.False(t, ok)
		require.Nil(t, notify)
	}
	expID, notify, ok := registry.GoalDeletionTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)
	registry.write(func(w registryWriter) { w.Put(fixtureHandle("7")) })
	notify("first")
	require.Equal(t, []string{"first"}, deleted)
}

func (h goalHandle) NotifyGoalEdited(oldText, newText string) { h.edited(oldText, newText) }

func TestGoalWritesNotifyBeforeResumingOriginalTask(t *testing.T) {
	s, store, settings := admissionFixture(t)
	registry := s.registry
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
	registry.write(func(w registryWriter) { w.Put(original); w.SetActive("7") })
	_, _, ok := registry.GoalAdditionTarget("7")
	require.False(t, ok)
	_, _, ok = registry.GoalEditTarget("7")
	require.False(t, ok)
	registry.execution = &execution{Scheduler: s}
	settings.EXPECT().ConcurrencyLimit().Return(true, 1).Twice()
	store.EXPECT().ApplyTaskAdmission(int64(7), "", true, "resume", false, "").
		Run(func(_ int64, _ string, _ bool, mode string, _ bool, _ string) {
			events = append(events, mode)
		}).Return(db.TaskAdmissionState{}, errors.New("admission failed after commit")).Twice()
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
	add("added")
	publish("old", "new")
	require.Equal(t, []string{"added", "resume", "old", "new", "resume"}, events)
	registry.write(func(w registryWriter) { w.Put(fixtureHandle("7")) })
	add("added")
	publish("old", "new")
	require.Equal(t, []string{"added", "resume", "old", "new", "resume", "added", "old", "new"}, events)
}
