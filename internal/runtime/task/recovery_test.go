package task

import (
	"context"
	"errors"
	"strconv"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

type recoveryEngine struct {
	controlEngine
	pause func(string, PauseCause)
}

func (e recoveryEngine) Pause(id string, cause PauseCause) { e.pause(id, cause) }

func TestStartupRestoresBarriersBeforeStartingAdmittedTasks(t *testing.T) {
	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	recovery := mockcomponent.NewMockTaskRecovery(t)
	intents := mockcomponent.NewMockTaskIntents(t)
	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "1", ExplorationID: 10}, Lifecycle: dto.TaskLifecycle{Status: "running"}},
		{Info: dto.TaskInfo{ID: "2", ExplorationID: 20}, Lifecycle: dto.TaskLifecycle{Status: "running", Paused: true}},
		{Info: dto.TaskInfo{ID: "3", ExplorationID: 30}, Lifecycle: dto.TaskLifecycle{Status: "running", Queued: true}},
		{Info: dto.TaskInfo{ID: "4", ExplorationID: 40}, Lifecycle: dto.TaskLifecycle{Status: "timeout"}},
		{Info: dto.TaskInfo{ID: "5", ExplorationID: 50}, Lifecycle: dto.TaskLifecycle{Status: "done"}},
	}, nil).Once()
	var events []string
	for id, exp := range []int64{10, 20, 30, 40} {
		intents.EXPECT().ResetRunningIntents(exp).Run(func(int64) {
			events = append(events, "reset "+strconv.Itoa(id+1))
		}).Return(1, nil).Once()
	}
	r := &taskRegistry{execution: &execution{
		Context: app, Recovery: recovery, Intents: intents,
		Engine: &recoveryEngine{pause: func(id string, cause PauseCause) {
			require.Equal(t, PauseOnReload, cause)
			events = append(events, "pause "+id)
		}, controlEngine: controlEngine{lifecycleRunner: lifecycleRunner{
			deadline: func(ctx context.Context, h Handle) {
				require.Same(t, app, ctx)
				events = append(events, "clock "+h.TaskID())
			},
			run: func(ctx context.Context, h Handle) {
				require.Same(t, app, ctx)
				events = append(events, "run "+h.TaskID())
			},
		}}},
	}}
	existing := NewHandle(fixtureHandle("5").Info(), LifecycleSnapshot{Status: "running"}, LLMState{}, nil)
	r.write(func(w registryWriter) { w.Put(existing); w.SetActive("5") })
	r.restoreOnStartup()
	require.Equal(t, []string{
		"reset 1", "clock 1", "reset 2", "pause 2", "clock 2", "reset 3", "clock 3", "reset 4",
		"run 5", "run 2", "run 1",
	}, events)
	require.Same(t, existing, r.exact("5"))
}

func TestRestoreTaskAppliesBarrierOnlyToRequestedHandle(t *testing.T) {
	recovery := mockcomponent.NewMockTaskRecovery(t)
	recovery.EXPECT().ListTasks().Return([]dto.TaskInitialState{
		{Info: dto.TaskInfo{ID: "7", TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Paused: true, Status: "done"}},
		{Info: dto.TaskInfo{ID: "8", TimeoutSeconds: 60}, Lifecycle: dto.TaskLifecycle{Paused: true, Status: "running"}},
	}, nil).Twice()
	recovery.EXPECT().ListTasks().Return(nil, errors.New("read failed")).Once()
	var paused []string
	var deadlines []Handle
	r := &taskRegistry{execution: &execution{
		Context: t.Context(), Recovery: recovery,
		Engine: &recoveryEngine{pause: func(id string, cause PauseCause) {
			require.Equal(t, PauseOnReload, cause)
			paused = append(paused, id)
		}, controlEngine: controlEngine{lifecycleRunner: lifecycleRunner{deadline: func(ctx context.Context, h Handle) {
			require.Same(t, t.Context(), ctx)
			deadlines = append(deadlines, h)
		}}}},
	}}
	archive := archiveWorker{registry: r}
	archive.LoadRestoredTask(7)
	require.Equal(t, []string{"7"}, paused)
	require.Empty(t, deadlines)
	before := r.exact("8")
	require.NotNil(t, before)
	archive.LoadRestoredTask(8)
	require.Same(t, before, r.exact("8"))
	require.Equal(t, []string{"7", "8"}, paused)
	require.Len(t, deadlines, 1)
	require.Same(t, before, deadlines[0])
	archive.LoadRestoredTask(9)
	require.Len(t, deadlines, 1)
	require.Len(t, paused, 2)
}

func TestRestoreOnStartupRequiresExecutionBinding(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	require.ErrorContains(t, RestoreOnStartup(cfg), "not initialized")
	release, err := Bind(cfg, &taskRegistry{}, nil)
	require.NoError(t, err)
	defer release()
	require.ErrorIs(t, RestoreOnStartup(cfg), errExecutionUnavailable)
}
