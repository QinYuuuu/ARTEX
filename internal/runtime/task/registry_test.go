package task

import (
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/Autumn-27/norma/hook"
	"github.com/stretchr/testify/require"
)

// Check lock boundaries via real operations without exporting index mutexes.
func requireMembershipUnlocked(t *testing.T, index *taskstate.Index) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		index.Write(func(taskstate.Writer) {})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("membership must be unlocked before calling out")
	}
}

func requireLockHeld(t *testing.T, lock func() func()) {
	t.Helper()
	started, done := make(chan struct{}), make(chan struct{})
	go func() {
		close(started)
		lock()()
		close(done)
	}()
	<-started
	select {
	case <-done:
		t.Fatal("concurrent operation entered before publication")
	case <-time.After(20 * time.Millisecond):
	}
	t.Cleanup(func() {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("waiting operation never resumed after publication")
		}
	})
}

type fixtureHandle string

func (h fixtureHandle) Info() dto.TaskInfo {
	return dto.TaskInfo{ID: h.TaskID(), Description: h.TaskID(), ExplorationID: 70}
}
func (h fixtureHandle) Snapshot() TaskSnapshot { return TaskSnapshot{Info: h.Info()} }

func (h fixtureHandle) TaskID() string                           { return string(h) }
func (h fixtureHandle) LifecycleState() LifecycleState           { return LifecycleState{} }
func (h fixtureHandle) UpdateLifecycle(func(*LifecycleSnapshot)) {}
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
		requireMembershipUnlocked(t, registry.state())
		return []int64{3, 1}
	}}
	registry.state().Write(func(tasks taskstate.Writer) {
		tasks.Put(task)
		tasks.SetActive("7")
	})
	for _, id := range []string{"", "active", "007", " 7 ", "missing"} {
		require.Nil(t, registry.TaskSources(id))
	}
	require.Equal(t, []int64{3, 1}, registry.TaskSources("7"))
	registry.state().Write(func(tasks taskstate.Writer) { tasks.Delete("7") })
	require.Nil(t, registry.TaskSources("7"))
}

func TestRegistryExistsAndExplorationIDUseExactIDs(t *testing.T) {
	var r taskRegistry
	r.state().Write(func(w taskstate.Writer) {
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

	r.state().Write(func(w taskstate.Writer) { w.Delete("7") })
	require.False(t, r.Exists("7"))
	_, ok = r.ExplorationID("7")
	require.False(t, ok)
}

func TestRegistryLookupExactAndLifecycleStatus(t *testing.T) {
	var r taskRegistry
	active := &controlHandle{fixtureHandle: "7", state: LifecycleSnapshot{Status: "running"}}
	r.state().Write(func(w taskstate.Writer) {
		w.Put(active)
		w.SetActive("7")
	})
	task, ok := r.state().LookupExact("7")
	require.True(t, ok)
	require.Same(t, active, task)
	require.Equal(t, "running", r.state().LifecycleStatus("7"))
	// Display status is derived independently of the raw lifecycle field.
	require.Equal(t, "created", r.Get("7").Status)
	for _, id := range []string{"", "active", "007", "unknown"} {
		task, ok := r.state().LookupExact(id)
		require.False(t, ok)
		require.Nil(t, task)
		require.Empty(t, r.state().LifecycleStatus(id))
	}
	require.Same(t, active, r.state().Resolve(""))
	require.Same(t, active, r.state().Resolve("active"))
	require.Nil(t, r.state().Resolve("unknown"))
	r.Forget("7", 7)
	task, ok = r.state().LookupExact("7")
	require.False(t, ok)
	require.Nil(t, task)
	require.Empty(t, r.state().LifecycleStatus("7"))
}

func TestRegistrySelectionAndIsolation(t *testing.T) {
	first, second := NewRegistry().(*taskRegistry), NewRegistry().(*taskRegistry)
	first.state().Write(func(tasks taskstate.Writer) {
		tasks.Put(fixtureHandle("1"))
		require.True(t, tasks.SetActive("1"))
		require.False(t, tasks.SetActive("missing"))
		require.Equal(t, "1", tasks.ActiveID())
	})
	require.Empty(t, second.state().Ordered())
	require.Nil(t, second.state().Resolve("active"))
	first.state().Read(func(tasks taskstate.View) { require.Equal(t, fixtureHandle("1"), tasks.Active()) })
	first.state().Write(func(tasks taskstate.Writer) {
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
	registry.state().Write(func(tasks taskstate.Writer) {
		tasks.Put(queueHandle{fixtureHandle: "7", queued: func() bool {
			requireMembershipUnlocked(t, registry.state())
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

	registry.state().Write(func(tasks taskstate.Writer) { tasks.Delete("7") })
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
	registry.state().Write(func(tasks taskstate.Writer) {
		tasks.Put(explorationHandle{fixtureHandle: "7", snapshot: func() dto.ExplorationTask {
			requireMembershipUnlocked(t, registry.state())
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
	registry.state().Write(func(tasks taskstate.Writer) { tasks.SetActive("") })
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
	registry.state().Write(func(tasks taskstate.Writer) {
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
	registry.state().Write(func(tasks taskstate.Writer) { tasks.SetActive("") })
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
	registry.state().Write(func(tasks taskstate.Writer) {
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
	switched := make(chan bool, 1)
	go func() { switched <- registry.SelectActive("8") }()
	select {
	case ok := <-switched:
		close(resume)
		require.True(t, ok)
	case <-time.After(time.Second):
		close(resume)
		t.Fatal("reading the selected task must not block a selection change")
	}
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
	registry.state().Write(func(tasks taskstate.Writer) {
		tasks.Put(auditHandle{fixtureHandle: "7", snapshot: func() (dto.TaskAudit, bool) {
			requireMembershipUnlocked(t, registry.state())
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
	registry.state().Write(func(tasks taskstate.Writer) {
		for _, id := range []string{"7", "8"} {
			tasks.Put(workspaceHandle{fixtureHandle: fixtureHandle(id), notify: func() {
				requireMembershipUnlocked(t, registry.state())
				notified = append(notified, id)
			}})
		}
		tasks.SetActive("7")
	})
	registry.NotifyActive()
	require.True(t, registry.SelectActive("8"))
	registry.NotifyActive()
	registry.state().Write(func(tasks taskstate.Writer) { tasks.Delete("8") })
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
			registry.state().Write(func(w taskstate.Writer) { w.Put(task) })
			engine := testEngine()
			if tc.paused {
				engine.Pause("7", PauseByUser)
			}
			if tc.started {
				startIdleTask(t, engine.resources.Runs, task)
			}
			engine.resources.Resolve = func(h taskstate.Handle) (*agent.Planner, *agent.Worker) {
				require.Equal(t, task, h)
				require.False(t, tc.state.Terminal)
				require.False(t, tc.state.Queued || tc.state.Paused || tc.paused || (tc.exhausted && tc.started))
				requireMembershipUnlocked(t, registry.state())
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
	r.state().Write(func(w taskstate.Writer) {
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
	r.state().Write(func(w taskstate.Writer) {
		w.Put(older)
		w.Put(newer)
		w.Put(pinned)
	})
	list := r.state().Ordered()
	require.Equal(t, []taskstate.Handle{pinned, newer, older}, list)
	list[0] = nil
	require.Equal(t, pinned, r.state().Ordered()[0])
	r.Forget("1", 1)
	require.Equal(t, []taskstate.Handle{newer, older}, r.state().Ordered())
}

func TestTaskQueriesReadEngineAfterRemoval(t *testing.T) {
	r := &taskRegistry{}
	r.state().Write(func(w taskstate.Writer) { w.Put(fixtureHandle("7")) })
	require.False(t, r.IsDeleting("7"))
	require.Zero(t, r.LastActivity("7"))

	r.readEngine = testEngine()
	r.readEngine.resources.Runs.Index = r.state()
	r.readEngine.Touch("7")
	last := r.readEngine.LastActivity("7")
	require.NotZero(t, last)
	require.True(t, r.readEngine.resources.Runs.BeginDelete("7"))
	r.state().Write(func(w taskstate.Writer) { w.Delete("7") })
	require.True(t, r.IsDeleting("7"))
	require.False(t, r.IsDeleting("8"))
	require.Equal(t, last, r.LastActivity("7"))
}

func TestObservationKeepsSelectionAcrossRegistryChanges(t *testing.T) {
	r := &taskRegistry{}
	r.state().Write(func(w taskstate.Writer) {
		w.Put(fixtureHandle("7"))
		w.Put(fixtureHandle("8"))
		w.SetActive("7")
	})
	e := testEngine()
	r.readEngine = e
	e.resources.Resolve = func(h taskstate.Handle) (*agent.Planner, *agent.Worker) {
		if h.TaskID() == "7" {
			return readyForAdmission(h)
		}
		return nil, nil
	}
	startIdleTask(t, e.resources.Runs, r.state().Exact("7"))
	e.resources.Runs.Index = r.state()
	e.Touch("7")
	e.resources.Runs.BeginLLMCall("7")
	e.resources.Runs.BeginLLMCall("7")
	require.False(t, r.Ready())
	obs, ok := r.ResolveTask("active")
	require.True(t, ok)
	require.True(t, obs.Ready())
	r.state().Write(func(w taskstate.Writer) { w.SetActive("8"); w.Delete("7") })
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
	r.state().Write(func(w taskstate.Writer) { w.Put(fixtureHandle("7")) })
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
		requireMembershipUnlocked(t, registry.state())
		notifications++
	}}
	registry.state().Write(func(tasks taskstate.Writer) {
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

	registry.state().Write(func(tasks taskstate.Writer) { tasks.Delete("7") })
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
	s := &scheduler{Runs: &runState{Index: registry.state()}}
	var deleted []string
	original := goalHandle{fixtureHandle: "7", deleted: func(text string) {
		requireMembershipUnlocked(t, registry.state())
		deleted = append(deleted, text)
	}}
	registry.state().Write(func(w taskstate.Writer) { w.Put(original); w.SetActive("7") })
	for _, id := range []string{"", "active", "007", " 7 ", "8"} {
		_, notify, ok := s.GoalDeletionTarget(id)
		require.False(t, ok)
		require.Nil(t, notify)
	}
	expID, notify, ok := s.GoalDeletionTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)
	registry.state().Write(func(w taskstate.Writer) { w.Put(fixtureHandle("7")) })
	notify("first")
	require.Equal(t, []string{"first"}, deleted)
}

func (h goalHandle) NotifyGoalEdited(oldText, newText string) { h.edited(oldText, newText) }

func TestGoalWritesNotifyBeforeResumingOriginalTask(t *testing.T) {
	s, store, settings := admissionFixture(t)
	registry := &taskRegistry{data: s.Runs.Index}
	var events []string
	original := &goalHandle{fixtureHandle: "7", added: func(texts []string) {
		requireMembershipUnlocked(t, registry.state())
		require.Equal(t, []string{"added"}, texts)
		events = append(events, "added")
	}, edited: func(oldText, newText string) {
		requireMembershipUnlocked(t, registry.state())
		events = append(events, oldText, newText)
	}}
	registry.state().Write(func(w taskstate.Writer) { w.Put(original); w.SetActive("7") })
	expectSingleSlot(settings, 2)
	store.EXPECT().ApplyTaskAdmission(int64(7), "", true, "resume", false, "").
		Run(func(_ int64, _ string, _ bool, mode string, _ bool, _ string) {
			events = append(events, mode)
		}).Return(db.TaskAdmissionState{}, errors.New("admission failed after commit")).Twice()
	for _, id := range []string{"", "active", "007", "8"} {
		_, add, ok := s.GoalAdditionTarget(id)
		require.False(t, ok)
		require.Nil(t, add)
		_, publish, ok := s.GoalEditTarget(id)
		require.False(t, ok)
		require.Nil(t, publish)
	}
	expID, add, ok := s.GoalAdditionTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)
	expID, publish, ok := s.GoalEditTarget("7")
	require.True(t, ok)
	require.EqualValues(t, 70, expID)
	add("added")
	publish("old", "new")
	require.Equal(t, []string{"added", "resume", "old", "new", "resume"}, events)
	registry.state().Write(func(w taskstate.Writer) { w.Put(fixtureHandle("7")) })
	add("added")
	publish("old", "new")
	require.Equal(t, []string{"added", "resume", "old", "new", "resume", "added", "old", "new"}, events)
}

func TestTaskQuerySnapshotsOwnValuesWithoutServer(t *testing.T) {
	category, profile, active := int64(3), int64(4), int64(5)
	at := time.Unix(1_700_000_000, 123456789)
	lifecycle := LifecycleSnapshot{CategoryID: &category, SourceTaskIDs: []int64{1}, CompanyIDs: []int64{2},
		QueuedAt: at.UnixNano(), CompletedAt: at.Unix(), FirstRunAt: at.Unix(), DeadlineAt: at.Unix()}
	llm := LLMState{ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{4, 5}, ChainRevision: 6}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70, Description: "description", Goal: "goal", CreatedAt: at.Unix(),
		ParentRef: "1", CoverageEnabled: true, TimeoutSeconds: 300, PlanHeartbeatSeconds: 600}
	handle := taskstate.NewHandle(info, lifecycle, llm, nil)
	registry := &taskRegistry{}
	registry.state().Write(func(w taskstate.Writer) { w.Put(handle) })
	before := *registry.Get("7")
	require.Equal(t, info, before.Info)
	require.Equal(t, at.UnixNano(), before.Lifecycle.QueuedAt)
	require.Equal(t, at.Unix(), before.Lifecycle.CompletedAt)
	require.Equal(t, at.Unix(), before.Lifecycle.FirstRunAt)
	require.Equal(t, at.Unix(), before.Lifecycle.DeadlineAt)
	for _, snapshot := range []*TaskSnapshot{registry.Get("7"), &registry.List()[0]} {
		snapshot.Info.Description = "edited"
		*snapshot.Lifecycle.CategoryID, *snapshot.LLM.ProfileID, *snapshot.LLM.ActiveID = 99, 99, 99
		snapshot.Lifecycle.SourceTaskIDs[0], snapshot.Lifecycle.CompanyIDs[0], snapshot.LLM.ProfileIDs[0] = 99, 99, 99
		require.Equal(t, before, *registry.Get("7"))
	}
}
