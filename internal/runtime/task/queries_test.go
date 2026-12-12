package task

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type queryHandle struct {
	fixtureHandle
	pin   int64
	state DisplayState
}

func (h queryHandle) PinnedUnix() int64          { return h.pin }
func (h queryHandle) DisplayState() DisplayState { return h.state }

type queryEngine struct {
	readyFor        func(Handle) bool
	started, paused bool
	last            int64
}

func (e queryEngine) Ready() bool                 { return false }
func (e queryEngine) ReadyForTask(h Handle) bool  { return e.readyFor(h) }
func (e queryEngine) IsDeleting(id string) bool   { return id == "7" }
func (e queryEngine) IsPaused(string) bool        { return e.paused }
func (e queryEngine) Started(string) bool         { return e.started }
func (e queryEngine) ActiveLLMCalls(string) int64 { return 2 }
func (e queryEngine) LastActivity(string) int64   { return e.last }

func TestTaskDisplayStatusPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		state                  DisplayState
		paused, started, ready bool
		want                   string
	}{
		{"terminal", DisplayState{TerminalStatus: "timeout", Queued: true, Paused: true}, true, true, true, "timeout"},
		{"queued", DisplayState{Queued: true, Paused: true}, true, true, true, "queued"},
		{"paused", DisplayState{Paused: true}, false, true, true, "paused"},
		{"engine paused", DisplayState{ChainExhausted: true}, true, true, true, "paused"},
		{"exhausted but started", DisplayState{ChainExhausted: true}, false, true, false, "running"},
		{"exhausted before start", DisplayState{ChainExhausted: true}, false, false, false, "created"},
		{"started without model", DisplayState{}, false, true, false, "created"},
		{"ready before start", DisplayState{}, false, false, true, "created"},
		{"ready and started", DisplayState{}, false, true, true, "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := &Registry{}
			task := queryHandle{fixtureHandle: "7", state: tc.state}
			registry.Write(func(w Writer) { w.Put(task) })
			engine := queryEngine{paused: tc.paused, started: tc.started, readyFor: func(h Handle) bool {
				require.Equal(t, task, h)
				require.Empty(t, tc.state.TerminalStatus)
				require.False(t, tc.state.Queued || tc.state.Paused || tc.paused || (tc.state.ChainExhausted && tc.started))
				require.True(t, registry.state().mu.TryLock(), "readiness must run outside the membership lock")
				registry.state().mu.Unlock()
				return tc.ready
			}}
			q := &Queries{registry: registry, engine: engine}
			status, ok := q.TaskStatus("7")
			require.True(t, ok)
			require.Equal(t, tc.want, status)
			require.Equal(t, status, q.Get("7").Status)
			require.Equal(t, status, q.List()[0].Status)
		})
	}
}

func TestTaskQueriesOrderingAndExactIDs(t *testing.T) {
	r := &Registry{}
	q := &Queries{registry: r}
	require.Equal(t, []dto.Task{}, q.List())
	r.Write(func(w Writer) {
		for id, pin := range map[string]int64{"2": 0, "10": 0, "4": 100, "11": 100, "1": 200} {
			w.Put(queryHandle{fixtureHandle: fixtureHandle(id), pin: pin})
		}
		w.SetActive("1")
	})
	var ids []string
	for _, task := range q.List() {
		ids = append(ids, task.ID)
	}
	require.Equal(t, []string{"1", "11", "4", "10", "2"}, ids)
	require.Equal(t, "1", q.Get("1").ID)
	_, ok := q.TaskStatus("1")
	require.False(t, ok, "keep persisted status when the engine is unavailable")
	q.engine = queryEngine{readyFor: func(Handle) bool { return true }}
	for _, id := range []string{"", "active", "01", " 1 ", "missing"} {
		require.Nil(t, q.Get(id))
		_, ok := q.TaskStatus(id)
		require.False(t, ok)
	}
}

func TestTaskQueriesReadEngineAfterRemoval(t *testing.T) {
	r := &Registry{}
	r.Write(func(w Writer) { w.Put(fixtureHandle("7")) })
	q := &Queries{registry: r}
	require.False(t, q.IsDeleting("7"))
	require.Zero(t, q.LastActivity("7"))

	q.engine = queryEngine{last: 101}
	r.Write(func(w Writer) { w.Delete("7") })
	require.True(t, q.IsDeleting("7"))
	require.False(t, q.IsDeleting("8"))
	require.EqualValues(t, 101, q.LastActivity("7"))
}
