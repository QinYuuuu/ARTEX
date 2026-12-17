package trigger

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSerialQueuesDrainIndependently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, users, turns := newTestState(t)
		released := make(chan struct{}, 3)
		users.EXPECT().Begin(t.Context()).Return(t.Context(), func() { released <- struct{}{} }, true).Times(3)
		stop := make(chan struct{})
		turns.EXPECT().RunNew("a", "", "1").Run(func(_, _, _ string) { <-stop }).Return(nil).Once()
		turns.EXPECT().RunNew("a", "", "2").Return(nil).Once()
		turns.EXPECT().RunNew("b", "", "3").Return(nil).Once()
		serial := dto.TriggerBehavior{RunMode: "serial", MergeMode: "none"}
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "1"}, serial)
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "2"}, serial)
		q.Submit(dto.TriggerFire{AgentKey: "b", Message: "3"}, serial)
		synctest.Wait()
		require.Len(t, released, 1)
		turns.AssertNotCalled(t, "RunNew", "a", "", "2")
		close(stop)
		synctest.Wait()
		require.Len(t, released, 3)
		require.Empty(t, q.agents)
	})
}

func TestFailureReleasesSlotAndKeepsQueueDraining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, users, turns := newTestState(t)
		released := make(chan struct{}, 3)
		users.EXPECT().Begin(t.Context()).Return(t.Context(), func() { released <- struct{}{} }, true).Times(3)
		stop := make(chan struct{})
		mock.InOrder(
			turns.EXPECT().RunNew("a", "", "panic").Run(func(_, _, _ string) { <-stop; panic("boom") }).Once(),
			turns.EXPECT().RunNew("a", "", "error").Return(errors.New("create failed")).Once(),
			turns.EXPECT().RunNew("a", "", "ok").Return(nil).Once(),
		)
		for _, message := range []string{"panic", "error", "ok"} {
			q.Submit(dto.TriggerFire{AgentKey: "a", Message: message}, dto.TriggerBehavior{RunMode: "serial", MergeMode: "none"})
		}
		synctest.Wait()
		require.Empty(t, released)
		close(stop)
		synctest.Wait()
		require.Len(t, released, 3)
		require.Empty(t, q.agents)
	})
}

func TestDispatchRestoresUnmergedEventsBeforeExecution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, users, turns := newTestState(t)
		users.EXPECT().Begin(t.Context()).Return(t.Context(), func() {}, true).Times(3)
		stop := make(chan struct{})
		mock.InOrder(
			turns.EXPECT().RunNew("a", "", "initial").Run(func(_, _, _ string) { <-stop }).Return(nil).Once(),
			turns.EXPECT().RunNew("a", "合并触发 · task#1 · 2 条", mock.Anything).Return(nil).Once(),
			turns.EXPECT().RunNew("a", "", "other").Return(nil).Once(),
		)
		behavior := dto.TriggerBehavior{RunMode: "serial", MergeMode: "by_task"}
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "initial"}, behavior)
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "first", TaskID: 1, Mergeable: true}, behavior)
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "other", TaskID: 2, Mergeable: true}, behavior)
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "last", TaskID: 1, Mergeable: true}, behavior)
		close(stop)
		synctest.Wait()
		require.Empty(t, q.agents)
	})
}

func TestConcurrentSubmissionsRespectParallelLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const total, limit = 32, 3
		q, users, turns := newTestState(t)
		released := make(chan struct{}, total)
		users.EXPECT().Begin(t.Context()).Return(t.Context(), func() { released <- struct{}{} }, true).Times(total)
		stop := make(chan struct{})
		for i := range total {
			turns.EXPECT().RunNew("a", "", strconv.Itoa(i)).Run(func(_, _, _ string) { <-stop }).Return(nil).Once()
		}
		var submissions sync.WaitGroup
		for i := range total {
			submissions.Go(func() {
				q.Submit(dto.TriggerFire{AgentKey: "a", Message: strconv.Itoa(i)}, dto.TriggerBehavior{RunMode: "parallel", MaxParallel: limit})
			})
		}
		submissions.Wait()
		synctest.Wait()
		turns.AssertNumberOfCalls(t, "RunNew", limit)
		require.Empty(t, released)
		stop <- struct{}{}
		synctest.Wait()
		turns.AssertNumberOfCalls(t, "RunNew", limit+1)
		require.Len(t, released, 1)
		close(stop)
		synctest.Wait()
		require.Len(t, released, total)
		require.Empty(t, q.agents)
	})
}

func TestShutdownWaitsForFinalWriteAndStopsQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, users, turns := newTestState(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q.ctx = ctx
		var active sync.WaitGroup
		active.Add(1)
		users.EXPECT().Begin(ctx).Return(ctx, active.Done, true).Once()
		cleanup := make(chan struct{})
		turns.EXPECT().RunNew("a", "", "running").Run(func(_, _, _ string) {
			<-ctx.Done()
			<-cleanup
		}).Return(nil).Once()
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "running"}, dto.TriggerBehavior{})
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "pending"}, dto.TriggerBehavior{})
		cancel()
		q.Submit(dto.TriggerFire{AgentKey: "b"}, dto.TriggerBehavior{})
		stopped := make(chan struct{})
		go func() {
			active.Wait()
			close(stopped)
		}()
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("released application resources before the final write")
		default:
		}
		require.Equal(t, 1, q.agents["a"].active)
		close(cleanup)
		<-stopped
		require.Zero(t, q.agents["a"].active)
		require.Len(t, q.agents["a"].pending, 1)
		require.NotContains(t, q.agents, "b")
	})
}

func TestParallelPolicyChangeFillsAvailableSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q, users, turns := newTestState(t)
		users.EXPECT().Begin(t.Context()).Return(t.Context(), func() {}, true).Times(4)
		stop := make(chan struct{})
		for _, message := range []string{"running", "queued1", "queued2", "new"} {
			turns.EXPECT().RunNew("a", "", message).Run(func(_, _, _ string) { <-stop }).Return(nil).Once()
		}
		for _, message := range []string{"running", "queued1", "queued2"} {
			q.Submit(dto.TriggerFire{AgentKey: "a", Message: message}, dto.TriggerBehavior{RunMode: "serial", MergeMode: "all"})
		}
		synctest.Wait()
		turns.AssertNumberOfCalls(t, "RunNew", 1)
		q.Submit(dto.TriggerFire{AgentKey: "a", Message: "new"}, dto.TriggerBehavior{RunMode: "parallel", MaxParallel: 0})
		synctest.Wait()
		turns.AssertNumberOfCalls(t, "RunNew", 4)
		close(stop)
		synctest.Wait()
		require.Empty(t, q.agents)
	})
}
