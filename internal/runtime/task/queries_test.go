package task

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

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

type queryEngine struct {
	Engine
	readyFor        func(Handle) bool
	started, paused bool
	last            int64
}

func (e queryEngine) Ready() bool                 { return false }
func (e queryEngine) ReadyForTask(h Handle) bool  { return e.readyFor != nil && e.readyFor(h) }
func (e queryEngine) IsDeleting(id string) bool   { return id == "7" }
func (e queryEngine) IsPaused(string) bool        { return e.paused }
func (e queryEngine) Started(string) bool         { return e.started }
func (e queryEngine) ActiveLLMCalls(string) int64 { return 2 }
func (e queryEngine) LastActivity(string) int64   { return e.last }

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
			registry.Write(func(w Writer) { w.Put(task) })
			engine := queryEngine{paused: tc.paused, started: tc.started, readyFor: func(h Handle) bool {
				require.Equal(t, task, h)
				require.False(t, tc.state.Terminal)
				require.False(t, tc.state.Queued || tc.state.Paused || tc.paused || (tc.exhausted && tc.started))
				require.True(t, registry.state().mu.TryLock(), "readiness must run outside the membership lock")
				registry.state().mu.Unlock()
				return tc.ready
			}}
			q := &queries{registry: registry, engine: engine}
			status, ok := q.TaskStatus("7")
			require.True(t, ok)
			require.Equal(t, tc.want, status)
			require.Equal(t, status, q.Get("7").Status)
			require.Equal(t, status, q.List()[0].Status)
		})
	}
}

func TestTaskQueriesOrderingAndExactIDs(t *testing.T) {
	r := &taskRegistry{}
	q := &queries{registry: r}
	require.Equal(t, []TaskSnapshot{}, q.List())
	r.Write(func(w Writer) {
		for id, pin := range map[string]int64{"2": 0, "10": 0, "4": 100, "11": 100, "1": 200} {
			w.Put(queryHandle{fixtureHandle: fixtureHandle(id), pin: pin})
		}
		w.SetActive("1")
	})
	var ids []string
	for _, task := range q.List() {
		ids = append(ids, task.Info.ID)
	}
	require.Equal(t, []string{"1", "11", "4", "10", "2"}, ids)
	require.Equal(t, "1", q.Get("1").Info.ID)
	_, ok := q.TaskStatus("1")
	require.False(t, ok, "keep persisted status when the engine is unavailable")
	q.engine = queryEngine{readyFor: func(Handle) bool { return true }}
	for _, id := range []string{"", "active", "01", " 1 ", "missing"} {
		require.Nil(t, q.Get(id))
		_, ok := q.TaskStatus(id)
		require.False(t, ok)
	}
}

func TestRegistryOrderedReturnsFreshList(t *testing.T) {
	var r taskRegistry
	pinned := queryHandle{fixtureHandle: "1", pin: 42}
	older, newer := fixtureHandle("9"), fixtureHandle("10")
	r.Write(func(w Writer) {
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
	r.Write(func(w Writer) { w.Put(fixtureHandle("7")) })
	q := &queries{registry: r}
	require.False(t, q.IsDeleting("7"))
	require.Zero(t, q.LastActivity("7"))

	q.engine = queryEngine{last: 101}
	r.Write(func(w Writer) { w.Delete("7") })
	require.True(t, q.IsDeleting("7"))
	require.False(t, q.IsDeleting("8"))
	require.EqualValues(t, 101, q.LastActivity("7"))
}

func TestObservationKeepsSelectionAcrossRegistryChanges(t *testing.T) {
	r := &taskRegistry{}
	r.Write(func(w Writer) {
		w.Put(fixtureHandle("7"))
		w.Put(fixtureHandle("8"))
		w.SetActive("7")
	})
	q := &queries{registry: r, engine: queryEngine{
		started: true, last: 101, readyFor: func(h Handle) bool { return h.TaskID() == "7" },
	}}
	require.False(t, q.Ready())
	obs, ok := q.ResolveTask("active")
	require.True(t, ok)
	require.True(t, obs.Ready())
	r.Write(func(w Writer) { w.SetActive("8"); w.Delete("7") })
	require.Equal(t, "7", obs.TaskID())
	require.Equal(t, dto.TaskInfo{ID: "7", Description: "7", ExplorationID: 70}, obs.Info())
	require.Equal(t, EngineState{Ready: true, Started: true, LastActivity: 101, ActiveCalls: 2}, obs.State())
	next, ok := q.ResolveTask("")
	require.True(t, ok)
	require.Equal(t, "8", next.TaskID())
	require.Equal(t, "8", next.Info().ID)
	require.False(t, next.Ready())
	_, ok = q.ResolveTask("7")
	require.False(t, ok)
}

func TestObservationWithoutEngine(t *testing.T) {
	r := &taskRegistry{}
	r.Write(func(w Writer) { w.Put(fixtureHandle("7")) })
	q := &queries{registry: r}
	require.False(t, q.Ready())
	obs, ok := q.ResolveTask("7")
	require.True(t, ok)
	require.Equal(t, "7", obs.Info().ID)
	require.False(t, obs.Ready())
	require.Zero(t, obs.State())
}
