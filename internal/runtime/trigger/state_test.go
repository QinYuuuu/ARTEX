package trigger

import (
	"context"
	"sync"
	"testing"

	mocklife "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/lifecycle"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/stretchr/testify/require"
)

func newTestState(t *testing.T, users lifecycle.Group) Queue {
	t.Helper()
	queue, err := New(t.Context(), users)
	require.NoError(t, err)
	return queue
}

func admittedQueue(t *testing.T, count int) Queue {
	t.Helper()
	users := mocklife.NewMockGroup(t)
	users.EXPECT().Begin(t.Context()).Return(t.Context(), func() {}, true).Times(count)
	return newTestState(t, users)
}

func noBatch(t *testing.T) func(dto.TriggerBatch, func()) {
	t.Helper()
	return func(batch dto.TriggerBatch, finish func()) {
		t.Helper()
		require.Empty(t, batch.Events)
		require.Nil(t, finish)
	}
}

func TestSerialQueuesDrainIndependently(t *testing.T) {
	q := admittedQueue(t, 3)
	serial := dto.TriggerBehavior{RunMode: "serial"}
	first := dto.TriggerFire{AgentKey: "a", Message: "1"}
	second := dto.TriggerFire{AgentKey: "a", Message: "2"}
	other := dto.TriggerFire{AgentKey: "b"}
	batch, finish := q.Submit(first, serial)
	require.Equal(t, []dto.TriggerFire{first}, batch.Events)
	noBatch(t)(q.Submit(second, serial))
	batch, finishB := q.Submit(other, serial)
	require.Equal(t, []dto.TriggerFire{other}, batch.Events)
	noBatch(t)(q.Complete("b"))
	finishB()
	require.False(t, q.Idle())

	batch, finishNext := q.Complete("a")
	finish()
	require.Equal(t, []dto.TriggerFire{second}, batch.Events)
	noBatch(t)(q.Complete("a"))
	finishNext()
	require.True(t, q.Idle())
}

func TestRestorePreservesOrderAndLatestBehavior(t *testing.T) {
	q := admittedQueue(t, 4)
	serial := dto.TriggerBehavior{RunMode: "serial", MergeMode: "by_task"}
	parallel := dto.TriggerBehavior{RunMode: "parallel", MaxParallel: 2}
	one := dto.TriggerFire{AgentKey: "a", Message: "1"}
	two := dto.TriggerFire{AgentKey: "a", Message: "2"}
	three := dto.TriggerFire{AgentKey: "a", Message: "3"}
	_, finish := q.Submit(dto.TriggerFire{AgentKey: "a"}, serial)
	noBatch(t)(q.Submit(one, serial))
	noBatch(t)(q.Submit(two, serial))
	batch, finish1 := q.Complete("a")
	finish()
	require.Equal(t, dto.TriggerBatch{Events: []dto.TriggerFire{one, two}, Behavior: serial}, batch)

	// New arrivals cannot overtake events being selected, even if the
	// agent switches to parallel mode while selection is in progress.
	noBatch(t)(q.Submit(three, parallel))
	next, finish2 := q.Restore("a", batch.Events[1:])
	require.Equal(t, dto.TriggerBatch{Events: []dto.TriggerFire{two, three}, Behavior: parallel}, next)
	noBatch(t)(q.Restore("a", next.Events[1:]))
	last, finish3 := q.Complete("a")
	finish1()
	require.Equal(t, []dto.TriggerFire{three}, last.Events)
	noBatch(t)(q.Complete("a"))
	finish2()
	noBatch(t)(q.Complete("a"))
	finish3()
	require.True(t, q.Idle())
}

func TestConcurrentSubmissionsRespectParallelLimit(t *testing.T) {
	const total, limit = 32, 3
	q := admittedQueue(t, limit+1)
	var wg sync.WaitGroup
	started := make(chan func(), total)
	for i := range total {
		wg.Go(func() {
			_, finish := q.Submit(dto.TriggerFire{AgentKey: "a", TaskID: int64(i)}, dto.TriggerBehavior{RunMode: "parallel", MaxParallel: limit})
			if finish != nil {
				started <- finish
			}
		})
	}
	wg.Wait()
	close(started)
	require.Len(t, started, limit)
	batch, release := q.Complete("a")
	(<-started)()
	require.Len(t, batch.Events, total-limit)
	noBatch(t)(q.Restore("a", nil))
	for finish := range started {
		noBatch(t)(q.Complete("a"))
		finish()
	}
	noBatch(t)(q.Complete("a"))
	release()
	require.True(t, q.Idle())
}

func TestAdmissionRejectionLeavesQueuedRunUnstarted(t *testing.T) {
	users := mocklife.NewMockGroup(t)
	users.EXPECT().Begin(t.Context()).Return(nil, nil, false).Once()
	q := newTestState(t, users)
	noBatch(t)(q.Submit(dto.TriggerFire{AgentKey: "a"}, dto.TriggerBehavior{}))
	require.False(t, q.Idle())
}

func TestCanceledContextStopsFurtherAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	users := mocklife.NewMockGroup(t)
	users.EXPECT().Begin(ctx).Return(ctx, func() {}, true).Once()
	q, err := New(ctx, users)
	require.NoError(t, err)
	_, finish := q.Submit(dto.TriggerFire{AgentKey: "a"}, dto.TriggerBehavior{})
	noBatch(t)(q.Submit(dto.TriggerFire{AgentKey: "a"}, dto.TriggerBehavior{}))
	cancel()
	noBatch(t)(q.Complete("a"))
	finish()
	require.False(t, q.Idle())
}

func TestBindingPreservesStateAndRejectsInvalid(t *testing.T) {
	users := mocklife.NewMockGroup(t)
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
	_, err = Bind(cfg, newTestState(t, users))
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
	_, err := New(context.Background(), nil)
	require.ErrorContains(t, err, "admission is required")
}
