package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/stretchr/testify/require"
)

func TestConversationRuntimeSharesStateAndCancellation(t *testing.T) {
	s := &Server{ctx: t.Context(), chatBusy: map[string]bool{}, chatCancel: map[string]context.CancelCauseFunc{}}
	first := s.conversationRuntime()
	second := s.conversationRuntime()
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if first.Acquire(7) {
				admitted.Add(1)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), admitted.Load())
	require.True(t, second.Running([]int64{7})[7])
	require.False(t, second.Acquire(7))
	ctx, cancel := s.conversationRunContext(7, s.convBusyKey(7))
	defer cancel(nil)
	require.True(t, second.Cancel(7))
	require.ErrorIs(t, context.Cause(ctx), agent.AbortChatStoppedByUser)
	require.False(t, second.Cancel(8))
	s.finishConversation(s.convBusyKey(7), cancel)
	require.False(t, second.Running([]int64{7})[7])
	require.False(t, second.Cancel(7))
	require.True(t, first.Acquire(7), "completion releases the shared busy marker")
}
