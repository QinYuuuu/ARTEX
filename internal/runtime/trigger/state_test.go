package trigger

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/stretchr/testify/require"
)

type popPolicy struct {
	started chan Run
	release chan struct{}
}

func (p *popPolicy) Coalesce(queue []Run, _ Behavior) (Run, []Run) {
	return queue[0], queue[1:]
}

func (p *popPolicy) Execute(run Run) {
	p.started <- run
	<-p.release
}

func newTestState(t *testing.T, users *lifecycle.Group) *State {
	t.Helper()
	state, err := New(t.Context(), users)
	require.NoError(t, err)
	return state
}

func TestSerialQueueRunsOneAtATimeAndDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		users := &lifecycle.Group{}
		state := newTestState(t, users)
		policy := &popPolicy{started: make(chan Run, 4), release: make(chan struct{})}
		state.Submit("a", Behavior{RunMode: "serial"}, Run{AgentKey: "a", Message: "1"}, policy)
		state.Submit("a", Behavior{RunMode: "serial"}, Run{AgentKey: "a", Message: "2"}, policy)
		synctest.Wait()
		require.Len(t, policy.started, 1, "serial must not start the second run before the first ends")

		policy.release <- struct{}{}
		synctest.Wait()
		require.Len(t, policy.started, 2)

		policy.release <- struct{}{}
		users.Wait()
		require.True(t, state.Idle())
	})
}

func TestParallelQueueHonorsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		users := &lifecycle.Group{}
		state := newTestState(t, users)
		policy := &popPolicy{started: make(chan Run, 4), release: make(chan struct{})}
		behavior := Behavior{RunMode: "parallel", MaxParallel: 2}
		for _, message := range []string{"1", "2", "3"} {
			state.Submit("a", behavior, Run{AgentKey: "a", Message: message}, policy)
		}
		synctest.Wait()
		require.Len(t, policy.started, 2)

		policy.release <- struct{}{}
		synctest.Wait()
		require.Len(t, policy.started, 3)

		policy.release <- struct{}{}
		policy.release <- struct{}{}
		users.Wait()
		require.True(t, state.Idle())
	})
}

func TestCoalesceReceivesBehaviorAndRemainingQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		users := &lifecycle.Group{}
		state := newTestState(t, users)
		started := make(chan Run, 3)
		release := make(chan struct{})
		policy := &mergePolicy{started: started, release: release}
		behavior := Behavior{RunMode: "serial", MergeMode: "by_task"}
		// Occupy the only serial slot so the following fires are actually queued
		// together and can be coalesced by the policy.
		state.Submit("a", behavior, Run{AgentKey: "a", TaskID: 99, Message: "hold"}, policy)
		state.Submit("a", behavior, Run{AgentKey: "a", TaskID: 1, Message: "1"}, policy)
		state.Submit("a", behavior, Run{AgentKey: "a", TaskID: 1, Message: "2"}, policy)
		state.Submit("a", behavior, Run{AgentKey: "a", TaskID: 2, Message: "3"}, policy)
		synctest.Wait()
		require.Equal(t, "hold", (<-started).Message)

		release <- struct{}{}
		synctest.Wait()
		require.Equal(t, "1+2", (<-started).Message)
		release <- struct{}{}
		synctest.Wait()
		require.Equal(t, "3", (<-started).Message)
		release <- struct{}{}
		users.Wait()
		require.True(t, state.Idle())
		require.Equal(t, behavior, policy.seen)
	})
}

type mergePolicy struct {
	started chan Run
	release chan struct{}
	seen    Behavior
	called  bool
}

func (p *mergePolicy) Coalesce(queue []Run, behavior Behavior) (Run, []Run) {
	if !p.called {
		p.seen = behavior
		p.called = true
	}
	first := queue[0]
	if first.TaskID == 0 || len(queue) < 2 || queue[1].TaskID != first.TaskID {
		return first, queue[1:]
	}
	merged := first
	merged.Message = first.Message + "+" + queue[1].Message
	return merged, queue[2:]
}

func (p *mergePolicy) Execute(run Run) {
	p.started <- run
	<-p.release
}

func TestPanicReleasesSlotAndKeepsQueueDraining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		users := &lifecycle.Group{}
		state := newTestState(t, users)
		started := make(chan Run, 2)
		release := make(chan struct{})
		policy := &panicPolicy{started: started, release: release}
		state.Submit("a", Behavior{RunMode: "serial"}, Run{AgentKey: "a", Message: "boom"}, policy)
		state.Submit("a", Behavior{RunMode: "serial"}, Run{AgentKey: "a", Message: "ok"}, policy)
		synctest.Wait()
		require.Equal(t, "ok", (<-started).Message)
		release <- struct{}{}
		users.Wait()
		require.True(t, state.Idle())
	})
}

type panicPolicy struct {
	started chan Run
	release chan struct{}
}

func (p *panicPolicy) Coalesce(queue []Run, _ Behavior) (Run, []Run) {
	return queue[0], queue[1:]
}

func (p *panicPolicy) Execute(run Run) {
	if run.Message == "boom" {
		panic("boom")
	}
	p.started <- run
	<-p.release
}

func TestAdmissionRejectionLeavesQueuedRunUnstarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		users := &lifecycle.Group{}
		users.Seal()
		state := newTestState(t, users)
		policy := &popPolicy{started: make(chan Run, 1), release: make(chan struct{})}
		state.Submit("a", Behavior{RunMode: "serial"}, Run{AgentKey: "a", Message: "1"}, policy)
		synctest.Wait()
		require.Empty(t, policy.started)
		require.False(t, state.Idle(), "a rejected admission keeps the fire queued")
	})
}

func TestBindingPreservesStateAndRejectsInvalid(t *testing.T) {
	users := &lifecycle.Group{}
	state := newTestState(t, users)
	cfg := &config.Config{RuntimeID: t.Name()}
	for _, invalid := range []*config.Config{nil, {}} {
		_, err := Bind(invalid, state)
		require.ErrorContains(t, err, "ID is required")
		_, err = Lookup(invalid)
		require.ErrorContains(t, err, "ID is required")
	}
	_, err := Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = Bind(cfg, nil)
	require.ErrorContains(t, err, "state is required")
	release, err := Bind(cfg, state)
	require.NoError(t, err)
	_, err = Bind(cfg, &State{})
	require.ErrorContains(t, err, "already registered")
	for range 2 {
		got, err := Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, state, got)
	}
	release()
	_, err = Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestNewRejectsMissingDependencies(t *testing.T) {
	_, err := New(nil, &lifecycle.Group{})
	require.ErrorContains(t, err, "context is required")
	_, err = New(context.Background(), nil)
	require.ErrorContains(t, err, "admission is required")
}
