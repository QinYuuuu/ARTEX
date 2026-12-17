package cron

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestArchiveWorkerSkipsPollingOnRecoveryFailure(t *testing.T) {
	worker := mockruntime.NewMockArchiveWorker(t)
	worker.EXPECT().Recover().Return(false).Once()
	require.Nil(t, startTaskArchives(t.Context(), worker))
}

func TestArchivePollerSerializesRunsAndWaitsForCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		worker := mockruntime.NewMockArchiveWorker(t)
		wake := make(chan struct{}, 1)
		cleanup := make(chan struct{})
		cancelled := make(chan struct{})
		mock.InOrder(
			worker.EXPECT().Recover().Return(true).Once(),
			worker.EXPECT().Wake().Return(wake).Once(),
			worker.EXPECT().RunOne(mock.Anything).Return(nil).Twice(),
			worker.EXPECT().RunOne(mock.Anything).Run(func(ctx context.Context) {
				<-ctx.Done()
				close(cancelled)
				<-cleanup
			}).Return(nil).Once(),
		)
		var manager Manager
		start := func(ctx context.Context) func() { return startTaskArchives(ctx, worker) }
		require.True(t, manager.Start(t.Context(), "task-archive", start))
		require.False(t, manager.Start(t.Context(), "task-archive", start))
		synctest.Wait()
		worker.AssertNumberOfCalls(t, "RunOne", 1)
		wake <- struct{}{}
		synctest.Wait()
		worker.AssertNumberOfCalls(t, "RunOne", 2)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		worker.AssertNumberOfCalls(t, "RunOne", 3)
		wake <- struct{}{}
		stopped := make(chan struct{})
		go func() { manager.Stop(); close(stopped) }()
		<-cancelled
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("stop returned before archive cleanup")
		default:
		}
		close(cleanup)
		<-stopped
	})
}
