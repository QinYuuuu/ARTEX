package trigger

import (
	"testing"
	"testing/synctest"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestPanicReleasesSlotAndKeepsQueueDraining(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := mockruntime.NewMockTriggerQueue(t)
		conversations := mockcomponent.NewMockConversation(t)
		s := &service{store: &fakeStore{}, runtime: queue, run: conversations}
		first := dto.TriggerFire{AgentKey: "a", Message: "boom"}
		next := dto.TriggerFire{AgentKey: "a", Message: "ok"}
		behavior := dto.TriggerBehavior{RunMode: "serial", MergeMode: "all", MaxParallel: 5}
		released := make(chan string, 2)
		queue.EXPECT().Submit(first, behavior).Return(
			dto.TriggerBatch{Events: []dto.TriggerFire{first}, Behavior: behavior},
			func() { released <- "first" },
		).Once()
		mock.InOrder(
			conversations.EXPECT().RunNew("a", "", "boom").Panic("boom").Once(),
			queue.EXPECT().Complete("a").Return(
				dto.TriggerBatch{Events: []dto.TriggerFire{next}, Behavior: behavior},
				func() { released <- "next" },
			).Once(),
			conversations.EXPECT().RunNew("a", "", "ok").Return(nil).Once(),
			queue.EXPECT().Complete("a").Return(dto.TriggerBatch{}, nil).Once(),
		)
		s.Fire(first)
		synctest.Wait()
		require.Len(t, released, 2)
		require.ElementsMatch(t, []string{"first", "next"}, []string{<-released, <-released})
	})
}

func TestDispatchRestoresUnmergedEventsBeforeExecution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := mockruntime.NewMockTriggerQueue(t)
		conversations := mockcomponent.NewMockConversation(t)
		s := &service{runtime: queue, run: conversations}
		first := dto.TriggerFire{AgentKey: "a", Message: "first", TaskID: 1, Mergeable: true}
		other := dto.TriggerFire{AgentKey: "a", Message: "other", TaskID: 2, Mergeable: true}
		last := dto.TriggerFire{AgentKey: "a", Message: "last", TaskID: 1, Mergeable: true}
		behavior := dto.TriggerBehavior{RunMode: "serial", MergeMode: "by_task"}
		mock.InOrder(
			queue.EXPECT().Restore("a", []dto.TriggerFire{other}).Return(dto.TriggerBatch{}, nil).Once(),
			conversations.EXPECT().RunNew("a", "合并触发 · task#1 · 2 条", mock.Anything).Return(nil).Once(),
			queue.EXPECT().Complete("a").Return(dto.TriggerBatch{}, nil).Once(),
		)
		released := false
		s.dispatch(dto.TriggerBatch{Events: []dto.TriggerFire{first, other, last}, Behavior: behavior}, func() { released = true })
		synctest.Wait()
		require.True(t, released)
	})
}

func TestDispatchFillsAvailableParallelSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := mockruntime.NewMockTriggerQueue(t)
		conversations := mockcomponent.NewMockConversation(t)
		s := &service{runtime: queue, run: conversations}
		first := dto.TriggerFire{AgentKey: "a", Message: "first"}
		second := dto.TriggerFire{AgentKey: "a", Message: "second"}
		behavior := dto.TriggerBehavior{RunMode: "parallel", MaxParallel: 2}
		released := make(chan struct{}, 2)
		finish := func() { released <- struct{}{} }
		queue.EXPECT().Restore("a", []dto.TriggerFire{second}).Return(
			dto.TriggerBatch{Events: []dto.TriggerFire{second}, Behavior: behavior}, finish,
		).Once()
		queue.EXPECT().Complete("a").Return(dto.TriggerBatch{}, nil).Twice()
		stop := make(chan struct{})
		for _, event := range []dto.TriggerFire{first, second} {
			conversations.EXPECT().RunNew("a", "", event.Message).Run(func(_, _, _ string) { <-stop }).Return(nil).Once()
		}
		s.dispatch(dto.TriggerBatch{Events: []dto.TriggerFire{first, second}, Behavior: behavior}, finish)
		synctest.Wait()
		conversations.AssertNumberOfCalls(t, "RunNew", 2)
		require.Empty(t, released)
		close(stop)
		synctest.Wait()
		require.Len(t, released, 2)
	})
}
