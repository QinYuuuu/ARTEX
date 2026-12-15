package server

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestRunnerConcurrentStartsUseOnePoolAndOnePlanner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		task := newTestHandle(dto.TaskInfo{ID: "7", ExplorationID: 70, TimeoutSeconds: 60})
		s := testTaskServer(t, &Runtime{registry: registryForTest("7", task)})
		runner := s.runner.(taskRunner)
		settings := mockcomponent.NewMockSettings(t)
		settings.EXPECT().Workers().Return(2)
		runner.settings = settings
		intents := mockcomponent.NewMockTaskIntents(t)
		runner.Intents = intents
		runner.Resolve = func(taskruntime.Handle) (*agent.Planner, *agent.Worker) {
			return &agent.Planner{}, &agent.Worker{}
		}
		intents.EXPECT().HasActiveIntent(int64(70)).Return(false, nil).Once()
		for _, name := range []string{"work#1", "work#2"} {
			// The first poll is immediate, the second follows the idle delay.
			intents.EXPECT().ClaimNext(int64(70), name).Return(nil).Twice()
		}
		intents.EXPECT().HasOpenGoal(int64(70)).Return(false, nil).Once()
		intents.EXPECT().HasActiveIntent(int64(70)).Return(true, nil).Once()
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() { runner.Run(t.Context(), task) })
		}
		wg.Wait()
		synctest.Wait()
		require.True(t, s.reader.Started("7"))
		require.True(t, s.deadlines.Started("7"))
		require.NotZero(t, s.reader.LastActivity("7"))
		time.Sleep(time.Second)
		synctest.Wait()
		runner.StopTask("7")
		require.False(t, s.reader.Started("7"))
		require.False(t, s.deadlines.Started("7"))
		require.Zero(t, s.reader.LastActivity("7"))
		time.Sleep(2 * time.Second)
	})
}
