package llm

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	"github.com/stretchr/testify/require"
)

func TestConversationExecutionReadsLiveModelsAndSharesCache(t *testing.T) {
	var owner lifecycle.Group
	models := Execution{Runtime: &Runtime{}}
	execution := ConversationExecution{Admission: &owner, Models: &models}
	_, err := execution.Runner(dto.Conversation{})
	var unavailable *apperrors.Error
	require.ErrorAs(t, err, &unavailable)
	require.Equal(t, apperrors.Unavailable, unavailable.Kind)
	require.EqualError(t, err, models.ChatUnavailableReason())

	// Registration precedes model publication in server startup. Resolve through
	// the same slot after publication, retaining binding-over-pin precedence.
	ready, _, _ := agentFixture(t)
	models = ready.Execution
	pin := int64(1)
	first, err := execution.Runner(dto.Conversation{AgentKey: "bound", LLMProfileID: &pin})
	require.NoError(t, err)
	second, err := execution.Runner(dto.Conversation{AgentKey: "bound", LLMProfileID: &pin})
	require.NoError(t, err)
	require.Same(t, first.(conversationRunner).chat, second.(conversationRunner).chat)
	require.Same(t, models.ResolveChat("bound", &pin), first.(conversationRunner).chat)
	require.NotSame(t, models.ResolveChat("", &pin), first.(conversationRunner).chat)
	require.Equal(t, models.Dir, first.(conversationRunner).dir)
}

func TestConversationExecutionBorrowsApplicationAdmission(t *testing.T) {
	var owner lifecycle.Group
	execution := ConversationExecution{Admission: &owner}
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, finish, ok := execution.Begin(parent)
	require.True(t, ok)
	defer finish()
	cancel()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	finish()

	ctx, finish, ok = execution.Begin(t.Context())
	require.True(t, ok)
	defer finish()
	cause := errors.New("application stopped")
	owner.Cancel(cause)
	require.ErrorIs(t, context.Cause(ctx), cause)
	_, _, ok = execution.Begin(t.Context())
	require.False(t, ok)
	finish()
	owner.Wait()
}

type conversationAgentFunc func(context.Context, string, string, string, int, time.Duration, bool, func(db.Activity)) (string, error)

func (f conversationAgentFunc) Chat(ctx context.Context, key, session, message string, turns int, duration time.Duration, search bool, emit func(db.Activity)) (string, error) {
	return f(ctx, key, session, message, turns, duration, search, emit)
}

func TestConversationRunnerPreservesInputAndActivity(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	failure := errors.New("model failed")
	input, output, read, write := 1, 2, 3, 4
	var got convruntime.Activity
	runner := conversationRunner{
		dir: dir,
		chat: conversationAgentFunc(func(c context.Context, key, session, message string, turns int, duration time.Duration, search bool, emit func(db.Activity)) (string, error) {
			require.Equal(t, ctx, c)
			require.Equal(t, "custom", key)
			require.Equal(t, "session", session)
			require.Equal(t, 5, turns)
			require.Equal(t, 7*time.Second, duration)
			require.True(t, search)
			require.Equal(t, "hello\n\n【用户上传的附件】(绝对路径，需要时用 Read/Bash 查看)：\n- "+filepath.Join(dir, "sessions/session/uploads/a.txt")+"（1 B）", message)
			emit(db.Activity{Worker: "custom", Kind: "tool_result", Tool: "read", ToolUseID: "use", IsError: true,
				Summary: "summary", Detail: "detail", InputTokens: &input, OutputTokens: &output, CacheReadTokens: &read, CacheWriteTokens: &write})
			return "", failure
		}),
	}
	err := runner.Chat(ctx, "custom", "session", "hello", []dto.ChatAttachment{{Path: "uploads/a.txt", Size: 1}},
		5, 7*time.Second, true, func(activity convruntime.Activity) { got = activity })
	require.ErrorIs(t, err, failure)
	require.Equal(t, convruntime.Activity{Worker: "custom", Kind: "tool_result", Tool: "read", ToolUseID: "use", IsError: true,
		Summary: "summary", Detail: "detail", InputTokens: &input, OutputTokens: &output, CacheReadTokens: &read, CacheWriteTokens: &write}, got)
}
