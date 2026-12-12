package server

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestConversationRunPublishesCancellationBeforeLaunch(t *testing.T) {
	owner, stop := context.WithCancel(t.Context())
	defer stop()
	s := &Server{ctx: owner}
	require.True(t, s.conversationTurns.Acquire(7))
	ctx, cancel := s.conversationRunContext(7)
	defer cancel(nil)
	require.True(t, s.conversationTurns.Cancel(7, agent.AbortChatStoppedByUser))
	require.ErrorIs(t, context.Cause(ctx), agent.AbortChatStoppedByUser)
	require.True(t, s.conversationTurns.Running([]int64{7})[7])
	require.NoError(t, owner.Err())
	s.conversationTurns.Finish(7, cancel, agent.AbortChatTurnFinished)
	require.True(t, s.conversationTurns.Idle())

	ctx, cancel = s.conversationRunContext(8)
	defer cancel(nil)
	stop()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestConversationRejectedByLifecycleReleasesState(t *testing.T) {
	for _, syncRun := range []bool{false, true} {
		s := &Server{ctx: t.Context(), m: &Manager{}}
		s.m.users.Seal()
		s.conversationTurns.MarkBusy(7)
		c := &db.Conversation{ID: 7}
		if syncRun {
			s.runConversationSync(c, "hello")
		} else {
			s.runConversation(c, "hello")
		}
		require.True(t, s.conversationTurns.Idle())
		require.False(t, s.conversationTurns.Cancel(7, agent.AbortChatStoppedByUser))
		require.True(t, s.conversationTurns.Acquire(7))
	}
}
