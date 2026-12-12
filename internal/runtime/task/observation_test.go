package task

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestObservationKeepsSelectionAcrossRegistryChanges(t *testing.T) {
	r := &Registry{}
	r.Write(func(w Writer) {
		w.Put(fixtureHandle("7"))
		w.Put(fixtureHandle("8"))
		w.SetActive("7")
	})
	q := &Queries{registry: r, engine: queryEngine{
		started: true, last: 101, readyFor: func(h Handle) bool { return h.TaskID() == "7" },
	}}
	require.False(t, q.Ready())
	obs, ok := q.ResolveTask("active")
	require.True(t, ok)
	require.True(t, obs.Ready())
	r.Write(func(w Writer) { w.SetActive("8"); w.Delete("7") })
	require.Equal(t, TaskInfo{ID: "7", Description: "7", ExplorationID: 70}, obs.Info())
	require.Equal(t, EngineState{Ready: true, Started: true, LastActivity: 101, ActiveCalls: 2}, obs.State())
	next, ok := q.ResolveTask("")
	require.True(t, ok)
	require.Equal(t, "8", next.Info().ID)
	require.False(t, next.Ready())
	_, ok = q.ResolveTask("7")
	require.False(t, ok)
}

func TestObservationWithoutEngine(t *testing.T) {
	r := &Registry{}
	r.Write(func(w Writer) { w.Put(fixtureHandle("7")) })
	q := &Queries{registry: r}
	require.False(t, q.Ready())
	obs, ok := q.ResolveTask("7")
	require.True(t, ok)
	require.Equal(t, "7", obs.Info().ID)
	require.False(t, obs.Ready())
	require.Zero(t, obs.State())
}
