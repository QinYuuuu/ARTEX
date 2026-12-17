package trigger

import (
	"testing"

	mocklife "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/lifecycle"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func newTestState(t *testing.T) (*state, *mocklife.MockGroup, *mockruntime.MockConversationRuntime) {
	t.Helper()
	users := mocklife.NewMockGroup(t)
	turns := mockruntime.NewMockConversationRuntime(t)
	return &state{ctx: t.Context(), admission: users, turns: turns, agents: make(map[string]*agentQueue)}, users, turns
}

func TestRestorePreservesOrderAndLatestBehavior(t *testing.T) {
	q, users, _ := newTestState(t)
	users.EXPECT().Begin(t.Context()).Return(t.Context(), func() {}, true).Times(4)
	serial := dto.TriggerBehavior{RunMode: "serial", MergeMode: "by_task"}
	parallel := dto.TriggerBehavior{RunMode: "parallel", MaxParallel: 2}
	one := dto.TriggerFire{AgentKey: "a", Message: "1"}
	two := dto.TriggerFire{AgentKey: "a", Message: "2"}
	three := dto.TriggerFire{AgentKey: "a", Message: "3"}
	initial := q.enqueue(dto.TriggerFire{AgentKey: "a"}, serial)
	require.Zero(t, q.enqueue(one, serial))
	require.Zero(t, q.enqueue(two, serial))
	first := q.complete("a")
	initial.finish()
	require.Equal(t, []dto.TriggerFire{one, two}, first.events)
	require.Equal(t, serial, first.behavior)

	// A new submission cannot overtake the batch being merged, even if
	// the agent switches to parallel mode during selection.
	require.Zero(t, q.enqueue(three, parallel))
	next := q.restore("a", first.events[1:])
	require.Equal(t, []dto.TriggerFire{two, three}, next.events)
	require.Equal(t, parallel, next.behavior)
	require.Zero(t, q.restore("a", next.events[1:]))
	last := q.complete("a")
	first.finish()
	require.Equal(t, []dto.TriggerFire{three}, last.events)
	require.Zero(t, q.complete("a"))
	next.finish()
	require.Zero(t, q.complete("a"))
	last.finish()
	require.Empty(t, q.agents)
}

func TestAdmissionRejectionLeavesQueuedRunUnstarted(t *testing.T) {
	q, users, _ := newTestState(t)
	users.EXPECT().Begin(t.Context()).Return(nil, nil, false).Once()
	event := dto.TriggerFire{AgentKey: "a"}
	q.Submit(event, dto.TriggerBehavior{})
	require.Zero(t, q.agents["a"].active)
	require.Equal(t, []dto.TriggerFire{event}, q.agents["a"].pending)
}

func TestBindingPreservesStateAndRejectsInvalid(t *testing.T) {
	queue, users, _ := newTestState(t)
	cfg := &config.Config{RuntimeID: t.Name()}
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Bind(invalid, t.Context(), users)
		require.ErrorContains(t, err, "ID is required")
		_, err = Lookup(invalid)
		require.ErrorContains(t, err, "ID is required")
	}
	_, err := Bind(cfg, t.Context(), nil)
	require.ErrorContains(t, err, "admission is required")
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := bind(cfg.RuntimeID, queue)
	require.NoError(t, err)
	t.Cleanup(release)
	other, _, _ := newTestState(t)
	_, err = bind(cfg.RuntimeID, other)
	require.ErrorContains(t, err, "already registered")
	for range 2 {
		got, err := Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, queue, got)
	}
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}
