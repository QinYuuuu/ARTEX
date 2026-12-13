package conversation

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/stretchr/testify/require"
)

var executionModes = []struct {
	name  string
	async bool
	run   func(*State, context.Context, Admission, int64, func(context.Context)) bool
}{
	{name: "start", async: true, run: (*State).Start},
	{name: "run", run: (*State).Run},
}

func TestStartPublishesCancellationBeforeReturning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state, users := &State{}, &lifecycle.Group{}
		require.True(t, state.Acquire(7))
		started := make(chan context.Context, 1)
		cleanup := make(chan struct{})
		require.True(t, state.Start(t.Context(), users, 7, func(ctx context.Context) {
			started <- ctx
			<-cleanup
		}))
		// No wait for the goroutine to start: cancellation must already be visible.
		require.True(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
		require.ErrorIs(t, context.Cause(<-started), apperrors.AbortChatStoppedByUser)
		require.False(t, state.Acquire(7))
		close(cleanup)
		users.Wait()
		require.True(t, state.Idle())
		require.False(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
	})
}

func TestExecutionWaitsForCleanupBeforeReleasingStateAndResources(t *testing.T) {
	for _, mode := range executionModes {
		for _, stop := range []string{"manual", "application", "shutdown"} {
			t.Run(mode.name+"/"+stop, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					owner, cancelOwner := context.WithCancelCause(t.Context())
					defer cancelOwner(nil)
					state, users := &State{}, &lifecycle.Group{}
					require.True(t, state.Acquire(7))
					started := make(chan context.Context, 1)
					cleaning, cleanup := make(chan struct{}), make(chan struct{})
					returned := make(chan bool, 1)
					go func() {
						returned <- mode.run(state, owner, users, 7, func(ctx context.Context) {
							defer func() {
								close(cleaning)
								<-cleanup // Final writes/cleanup still need the shared resources.
							}()
							started <- ctx
							<-ctx.Done()
						})
					}()
					runCtx := <-started
					synctest.Wait()
					if mode.async {
						require.True(t, <-returned, "Start must return while execution is pending")
					} else {
						require.Empty(t, returned, "Run must block until execution and cleanup finish")
					}
					cause := errors.New("application stopped")
					switch stop {
					case "manual":
						cause = apperrors.AbortChatStoppedByUser
						require.True(t, state.Cancel(7, cause))
						require.NoError(t, owner.Err(), "stopping one conversation must not cancel the owner")
					case "application":
						cancelOwner(cause)
					case "shutdown":
						users.Cancel(cause)
					}
					<-cleaning
					require.ErrorIs(t, context.Cause(runCtx), cause)
					require.True(t, state.Running([]int64{7})[7])
					require.False(t, state.Acquire(7), "cancellation must not reopen admission during cleanup")
					joined := make(chan struct{})
					go func() { users.Wait(); close(joined) }()
					synctest.Wait()
					select {
					case <-joined:
						t.Fatal("shared resources could be released before conversation cleanup")
					default:
					}
					close(cleanup)
					<-joined
					if !mode.async {
						require.True(t, <-returned)
					}
					require.True(t, state.Idle())
					require.False(t, state.Cancel(7, cause))
					require.True(t, state.Acquire(7))
				})
			})
		}
	}
}

func TestExecutionRejectionReleasesStateWithoutCallingExecutor(t *testing.T) {
	for _, mode := range executionModes {
		t.Run(mode.name, func(t *testing.T) {
			state, users := &State{}, &lifecycle.Group{}
			users.Seal()
			state.MarkBusy(7)
			require.False(t, mode.run(state, t.Context(), users, 7, func(context.Context) {
				t.Error("sealed lifecycle invoked the executor")
			}))
			users.Wait()
			require.True(t, state.Idle())
			require.False(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
			require.True(t, state.Acquire(7))
		})
	}
}

func TestExecutionCompletionPreservesContextAndFinishesTurn(t *testing.T) {
	for _, mode := range executionModes {
		t.Run(mode.name, func(t *testing.T) {
			state, users := &State{}, &lifecycle.Group{}
			type contextKey struct{}
			owner := context.WithValue(t.Context(), contextKey{}, "conversation metadata")
			state.MarkBusy(7)
			observed := make(chan context.Context, 1)
			require.True(t, mode.run(state, owner, users, 7, func(ctx context.Context) {
				observed <- ctx
			}))
			users.Wait()
			ctx := <-observed
			require.Equal(t, "conversation metadata", ctx.Value(contextKey{}))
			require.ErrorIs(t, context.Cause(ctx), apperrors.AbortChatTurnFinished)
			require.NoError(t, owner.Err())
			require.True(t, state.Idle())
		})
	}
}

func TestRunPanicStillReleasesStateAndLifecycle(t *testing.T) {
	state, users := &State{}, &lifecycle.Group{}
	state.MarkBusy(7)
	require.PanicsWithValue(t, "execution failed", func() {
		state.Run(t.Context(), users, 7, func(context.Context) { panic("execution failed") })
	})
	users.Wait()
	require.True(t, state.Idle())
	require.False(t, state.Cancel(7, apperrors.AbortChatStoppedByUser))
}
